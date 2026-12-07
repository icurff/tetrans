package telegrammanager

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/query"
	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/tg"
)

type Status struct {
	UserID      int64  `json:"userId,omitempty"`
	Connected   bool   `json:"connected"`
	DisplayName string `json:"displayName"`
	Phone       string `json:"phone"`
	AuthStep    string `json:"authStep"`
	Error       string `json:"error,omitempty"`
}

type Chat struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Type  string `json:"type"`
	Forum bool   `json:"forum"`
}

type Topic struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Closed bool   `json:"closed"`
}

type Manager struct {
	client          *telegram.Client
	mu              sync.RWMutex
	authMu          sync.Mutex
	status          Status
	phone, codeHash string
	peers           map[string]tg.InputPeerClass
	forums          map[string]bool
	ready           bool
}

func New(client *telegram.Client) *Manager {
	return &Manager{client: client, status: Status{AuthStep: "connecting"}, peers: map[string]tg.InputPeerClass{"self": &tg.InputPeerSelf{}}, forums: make(map[string]bool)}
}

func (m *Manager) Run(ctx context.Context) error {
	err := m.client.Run(ctx, func(ctx context.Context) error {
		status, err := m.client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if status.Authorized {
			m.connected(status.User)
			_, _ = m.Chats(ctx)
		} else {
			m.mu.Lock()
			m.status.AuthStep = "phone"
			m.mu.Unlock()
		}
		m.mu.Lock()
		m.ready = true
		m.mu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	})
	m.mu.Lock()
	m.status.Connected = false
	m.ready = false
	if err != nil && ctx.Err() == nil {
		m.status.Error = err.Error()
	}
	m.mu.Unlock()
	return err
}

func (m *Manager) connected(user *tg.User) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = Status{Connected: true, AuthStep: "connected", UserID: user.ID, DisplayName: user.FirstName + " " + user.LastName, Phone: user.Phone}
}

func (m *Manager) Status() Status { m.mu.RLock(); defer m.mu.RUnlock(); return m.status }
func (m *Manager) Client() (*telegram.Client, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.client, m.status.Connected && m.ready
}
func (m *Manager) Peer(id string) (tg.InputPeerClass, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	peer, ok := m.peers[id]
	if !ok {
		return nil, errors.New("destination not found; refresh chats")
	}
	return peer, nil
}

func (m *Manager) Start(ctx context.Context, phone string) error {
	m.authMu.Lock()
	defer m.authMu.Unlock()
	if phone == "" {
		return errors.New("phone is required")
	}
	m.mu.RLock()
	ready := m.ready
	m.mu.RUnlock()
	if !ready {
		return errors.New("Telegram is still connecting or unavailable")
	}
	if m.Status().Connected {
		return errors.New("Telegram account already connected")
	}
	sent, err := m.client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return err
	}
	s, ok := sent.(*tg.AuthSentCode)
	if !ok {
		return errors.New("unsupported Telegram authentication response")
	}
	m.phone, m.codeHash = phone, s.PhoneCodeHash
	m.mu.Lock()
	m.status.AuthStep = "code"
	m.status.Error = ""
	m.mu.Unlock()
	return nil
}

func (m *Manager) Code(ctx context.Context, code string) error {
	m.authMu.Lock()
	defer m.authMu.Unlock()
	if m.Status().AuthStep != "code" {
		return errors.New("request a code first")
	}
	result, err := m.client.Auth().SignIn(ctx, m.phone, code, m.codeHash)
	if errors.Is(err, auth.ErrPasswordAuthNeeded) {
		m.mu.Lock()
		m.status.AuthStep = "password"
		m.mu.Unlock()
		return nil
	}
	if err != nil {
		return err
	}
	user, ok := result.User.(*tg.User)
	if !ok {
		return errors.New("unexpected Telegram user")
	}
	m.connected(user)
	_, _ = m.Chats(ctx)
	m.phone = ""
	m.codeHash = ""
	return nil
}

func (m *Manager) Password(ctx context.Context, password string) error {
	m.authMu.Lock()
	defer m.authMu.Unlock()
	if m.Status().AuthStep != "password" {
		return errors.New("2FA password is not expected")
	}
	result, err := m.client.Auth().Password(ctx, password)
	if err != nil {
		return err
	}
	user, ok := result.User.(*tg.User)
	if !ok {
		return errors.New("unexpected Telegram user")
	}
	m.connected(user)
	_, _ = m.Chats(ctx)
	m.phone = ""
	m.codeHash = ""
	return nil
}

func (m *Manager) Logout(ctx context.Context) error {
	m.authMu.Lock()
	defer m.authMu.Unlock()
	_, err := m.client.LogOut(ctx)
	m.mu.Lock()
	m.status = Status{AuthStep: "phone"}
	m.peers = map[string]tg.InputPeerClass{"self": &tg.InputPeerSelf{}}
	m.forums = make(map[string]bool)
	m.mu.Unlock()
	return err
}

func (m *Manager) Chats(ctx context.Context) ([]Chat, error) {
	if !m.Status().Connected {
		return nil, errors.New("Telegram is not connected")
	}
	items := []Chat{{ID: "self", Title: "Saved Messages", Type: "self"}}
	peers := map[string]tg.InputPeerClass{"self": &tg.InputPeerSelf{}}
	forums := make(map[string]bool)
	err := query.GetDialogs(m.client.API()).BatchSize(100).ForEach(ctx, func(_ context.Context, elem dialogs.Elem) error {
		if elem.Deleted() {
			return nil
		}
		switch p := elem.Peer.(type) {
		case *tg.InputPeerChat:
			c, ok := elem.Entities.Chat(p.ChatID)
			if !ok || c.Left || c.Deactivated {
				return nil
			}
			_, admin := c.GetAdminRights()
			if !c.Creator && !admin && (c.DefaultBannedRights.SendMessages || c.DefaultBannedRights.SendMedia) {
				return nil
			}
			id := "chat:" + strconv.FormatInt(c.ID, 10)
			items = append(items, Chat{ID: id, Title: c.Title, Type: "group"})
			peers[id] = p
		case *tg.InputPeerChannel:
			c, ok := elem.Entities.Channel(p.ChannelID)
			if !ok || c.Left || c.AccessHash == 0 {
				return nil
			}
			_, admin := c.GetAdminRights()
			if c.Broadcast && !c.Creator && !c.AdminRights.PostMessages {
				return nil
			}
			if !c.Creator && !admin && (c.DefaultBannedRights.SendMessages || c.DefaultBannedRights.SendMedia || c.BannedRights.SendMessages || c.BannedRights.SendMedia) {
				return nil
			}
			id := "channel:" + strconv.FormatInt(c.ID, 10)
			kind := "channel"
			if c.Megagroup {
				kind = "group"
			}
			items = append(items, Chat{ID: id, Title: c.Title, Type: kind, Forum: c.Forum})
			peers[id] = p
			forums[id] = c.Forum
		case *tg.InputPeerUser:
			u, ok := elem.Entities.User(p.UserID)
			if !ok || u.Self || u.Deleted || u.AccessHash == 0 {
				return nil
			}
			id := "user:" + strconv.FormatInt(u.ID, 10)
			items = append(items, Chat{ID: id, Title: fmt.Sprintf("%s %s", u.FirstName, u.LastName), Type: "user"})
			peers[id] = p
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.peers = peers
	m.forums = forums
	m.mu.Unlock()
	return items, nil
}

// Topics returns all available topics for a forum group.
func (m *Manager) Topics(ctx context.Context, destination string) ([]Topic, error) {
	m.mu.RLock()
	peer, exists := m.peers[destination]
	forum := m.forums[destination]
	connected := m.status.Connected && m.ready
	m.mu.RUnlock()
	if !connected || !exists || !forum {
		return nil, errors.New("forum group is unavailable")
	}
	return listTopics(ctx, peer, m.client.API().MessagesGetForumTopics)
}

func listTopics(ctx context.Context, peer tg.InputPeerClass, fetch func(context.Context, *tg.MessagesGetForumTopicsRequest) (*tg.MessagesForumTopics, error)) ([]Topic, error) {
	req := &tg.MessagesGetForumTopicsRequest{Peer: peer, Limit: 100}
	var result []Topic
	seen := make(map[int]bool)
	for {
		page, err := fetch(ctx, req)
		if err != nil {
			return nil, err
		}
		if len(page.Topics) == 0 {
			break
		}
		var last *tg.ForumTopic
		for _, item := range page.Topics {
			topic, ok := item.(*tg.ForumTopic)
			if !ok {
				continue
			}
			last = topic
			if !seen[topic.ID] {
				seen[topic.ID] = true
				if !topic.Hidden {
					result = append(result, Topic{ID: topic.ID, Title: topic.Title, Closed: topic.Closed})
				}
			}
		}
		if len(seen) >= page.Count {
			break
		}
		if last == nil || last.ID == req.OffsetTopic {
			return nil, errors.New("cannot paginate Telegram topics")
		}
		date := last.Date
		if !page.OrderByCreateDate {
			date = 0
			for _, item := range page.Messages {
				switch msg := item.(type) {
				case *tg.Message:
					if msg.ID == last.TopMessage {
						date = msg.Date
					}
				case *tg.MessageService:
					if msg.ID == last.TopMessage {
						date = msg.Date
					}
				}
			}
			if date == 0 {
				return nil, errors.New("cannot determine Telegram topic pagination")
			}
		}
		req.OffsetDate, req.OffsetID, req.OffsetTopic = date, last.TopMessage, last.ID
	}
	if result == nil {
		result = []Topic{}
	}
	return result, nil
}
