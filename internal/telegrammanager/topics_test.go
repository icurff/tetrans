package telegrammanager

import (
	"context"
	"testing"

	"github.com/gotd/td/tg"
)

func TestListTopicsPagination(t *testing.T) {
	calls := 0
	fetch := func(_ context.Context, req *tg.MessagesGetForumTopicsRequest) (*tg.MessagesForumTopics, error) {
		calls++
		if calls == 1 {
			return &tg.MessagesForumTopics{Count: 3, Topics: []tg.ForumTopicClass{&tg.ForumTopic{ID: 1, Title: "General", TopMessage: 10}, &tg.ForumTopic{ID: 7, Title: "News", TopMessage: 20}}, Messages: []tg.MessageClass{&tg.Message{ID: 20, Date: 123}}}, nil
		}
		if req.OffsetTopic != 7 || req.OffsetID != 20 || req.OffsetDate != 123 {
			t.Fatalf("wrong pagination offsets: %+v", req)
		}
		return &tg.MessagesForumTopics{Count: 3, Topics: []tg.ForumTopicClass{&tg.ForumTopic{ID: 9, Title: "Closed", Closed: true}}}, nil
	}
	topics, err := listTopics(context.Background(), &tg.InputPeerSelf{}, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(topics) != 3 || topics[1].ID != 7 || !topics[2].Closed {
		t.Fatalf("unexpected topics: %+v", topics)
	}
}

func TestListTopicsHiddenGeneral(t *testing.T) {
	fetch := func(_ context.Context, _ *tg.MessagesGetForumTopicsRequest) (*tg.MessagesForumTopics, error) {
		return &tg.MessagesForumTopics{Count: 1, Topics: []tg.ForumTopicClass{&tg.ForumTopic{ID: 1, Title: "General", Hidden: true}}}, nil
	}
	topics, err := listTopics(context.Background(), &tg.InputPeerSelf{}, fetch)
	if err != nil || len(topics) != 0 {
		t.Fatalf("topics=%v err=%v", topics, err)
	}
}
