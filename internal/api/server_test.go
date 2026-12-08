package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"teletransfer/internal/telegrammanager"
	"teletransfer/internal/transfer"
)

func TestAlbumTasksChunkInOrder(t *testing.T) {
	urls := make([]string, 21)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://example.com/%d", i)
	}
	groups := albumTasks(transfer.Task{Destination: "self", Rotation: 90, Caption: "caption"}, urls)
	if len(groups) != 3 {
		t.Fatalf("got %d groups", len(groups))
	}
	for i, count := range []int{10, 10, 1} {
		group := groups[i]
		if group.AlbumCount != count || len(group.URLs) != count || group.URLs[0] != urls[i*10] || group.Rotation != 90 || group.Caption != "caption" {
			t.Fatalf("group %d: %+v", i, group)
		}
	}
}

type fakeWorker struct{}

func (fakeWorker) Cancel(uint) bool                { return true }
func (fakeWorker) Speeds() map[uint]transfer.Speed { return nil }
func (fakeWorker) BeginLogout() bool               { return true }
func (fakeWorker) EndLogout()                      {}

func TestLoginAndAuthenticatedAPI(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := transfer.NewSecureStore(db, bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(store, telegrammanager.New(nil), fakeWorker{}, db, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	r := s.Router(http.NotFoundHandler())
	request := httptest.NewRequest("GET", "http://localhost/api/transfers", nil)
	response := httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 401 {
		t.Fatalf("unauthenticated: %d", response.Code)
	}
	request = httptest.NewRequest("POST", "http://localhost/api/auth/login", bytes.NewBufferString(`{"password":"test-password"}`))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("login: %d %s", response.Code, response.Body)
	}
	cookies := response.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatal("missing secure session cookie")
	}
	request = httptest.NewRequest("GET", "http://localhost/api/transfers", nil)
	request.AddCookie(cookies[0])
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("authenticated: %d", response.Code)
	}
	request = httptest.NewRequest("POST", "http://localhost/api/auth/logout", nil)
	request.AddCookie(cookies[0])
	request.Header.Set("Origin", "https://evil.example")
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatalf("cross-origin: %d", response.Code)
	}
	request = httptest.NewRequest("POST", "http://localhost/api/auth/logout", nil)
	request.AddCookie(cookies[0])
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 204 {
		t.Fatalf("logout: %d", response.Code)
	}
	request = httptest.NewRequest("GET", "http://localhost/api/transfers", nil)
	request.AddCookie(cookies[0])
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 401 {
		t.Fatalf("logged out: %d", response.Code)
	}
}

func TestExternalWebOrigin(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := transfer.NewSecureStore(db, bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(store, telegrammanager.New(nil), fakeWorker{}, db, "password")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetWebOrigin("https://frontend.example"); err != nil {
		t.Fatal(err)
	}
	r := s.Router(http.NotFoundHandler())
	for _, tc := range []struct {
		origin string
		want   int
	}{
		{"https://frontend.example", 200},
		{"https://evil.example", 403},
		{"http://frontend.example", 403},
		{"https://frontend.example.evil.test", 403},
	} {
		req := httptest.NewRequest("POST", "https://backend.example/api/auth/login", bytes.NewBufferString(`{"password":"password"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", tc.origin)
		recorder := httptest.NewRecorder()
		r.ServeHTTP(recorder, req)
		if recorder.Code != tc.want {
			t.Errorf("origin %q: got %d, want %d", tc.origin, recorder.Code, tc.want)
		}
	}
	if err := s.SetWebOrigin("https://frontend.example/path"); err == nil {
		t.Fatal("accepted origin with a path")
	}
}

func TestEditEndpointRejectsActiveTask(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := transfer.NewSecureStore(db, bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.CreateTask(transfer.Task{URL: "https://example.com/video?secret=token", Cookie: "private"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(store, telegrammanager.New(nil), fakeWorker{}, db, "password")
	if err != nil {
		t.Fatal(err)
	}
	r := s.Router(http.NotFoundHandler())
	path := fmt.Sprintf("/api/transfers/%d/edit", task.ID)
	response := httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
	if response.Code != 401 {
		t.Fatalf("unauthenticated edit: %d", response.Code)
	}
	login := httptest.NewRequest("POST", "/api/auth/login", bytes.NewBufferString(`{"password":"password"}`))
	login.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	r.ServeHTTP(response, login)
	request := httptest.NewRequest("GET", path, nil)
	request.AddCookie(response.Result().Cookies()[0])
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != 409 || bytes.Contains(response.Body.Bytes(), []byte("private")) || bytes.Contains(response.Body.Bytes(), []byte("token")) {
		t.Fatalf("active edit: %d %s", response.Code, response.Body)
	}
}
