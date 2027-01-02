package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/songtianlun/diarum/internal/embedding"
	"github.com/songtianlun/diarum/internal/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type mockStreamWriter struct {
	bytes.Buffer
	flushes int
}

func (w *mockStreamWriter) Flush() {
	w.flushes++
}

func withMockTransport(t *testing.T, fn roundTripFunc) {
	t.Helper()

	original := http.DefaultTransport
	http.DefaultTransport = fn
	t.Cleanup(func() {
		http.DefaultTransport = original
	})
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()

	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	return s
}

func newTestUser(t *testing.T, s *store.Store) *store.User {
	t.Helper()

	id, err := store.GenerateID()
	if err != nil {
		t.Fatalf("GenerateID: %v", err)
	}
	user, err := s.CreateUser("user_"+id, id+"@example.com", "hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user
}

func configureAISettings(t *testing.T, s *store.Store, userID string) {
	t.Helper()

	for key, value := range map[string]any{
		"ai.api_key":    "test-key",
		"ai.base_url":   "https://mock.local",
		"ai.chat_model": "chat-model",
	} {
		if err := s.SetSetting(userID, key, value, false); err != nil {
			t.Fatalf("SetSetting %s: %v", key, err)
		}
	}
}

func TestSearchPromptsAndHelpers(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	service := NewChatService(s, nil)

	first, err := s.InsertImportedDiary(user.ID, "", "2024-01-01", "A very sunny day", 4, nil, nil, "sunny", nil, "", 0, 0)
	if err != nil {
		t.Fatalf("InsertImportedDiary first: %v", err)
	}
	_, err = s.InsertImportedDiary(user.ID, "", "2024-01-02", "A rainy day", 2, nil, nil, "rainy", nil, "", 0, 0)
	if err != nil {
		t.Fatalf("InsertImportedDiary second: %v", err)
	}

	tools := service.getTools()
	if len(tools) != 4 {
		t.Fatalf("getTools = %#v", tools)
	}
	toolNames := make(map[string]bool, len(tools))
	for _, tool := range tools {
		toolNames[tool.Function.Name] = true
	}
	for _, name := range []string{"search_diaries", "get_diary", "list_diaries", "search_diaries_keyword"} {
		if !toolNames[name] {
			t.Fatalf("getTools missing %s: %#v", name, tools)
		}
	}

	results, err := service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{
		StartDate: "2024-01-01",
		EndDate:   "2024-01-01",
	})
	if err != nil {
		t.Fatalf("SearchDiariesByDateRange: %v", err)
	}
	if len(results) != 1 || results[0].ID != first.ID {
		t.Fatalf("SearchDiariesByDateRange results = %#v", results)
	}

	if !strings.Contains(service.buildAgentSystemPrompt(), "Today's date is:") {
		t.Fatal("buildAgentSystemPrompt should contain today's date")
	}

	formatted := service.formatDiariesForContext(results)
	if !strings.Contains(formatted, "Found 1 diary entries") || !strings.Contains(formatted, "A very sunny day") {
		t.Fatalf("formatDiariesForContext = %q", formatted)
	}
	if got := service.formatDiariesForContext(nil); got != "No diary entries found for the specified criteria." {
		t.Fatalf("formatDiariesForContext empty = %q", got)
	}

	if title, err := service.GenerateTitleFromUserMessage(context.Background(), user.ID, "<b>Hello</b>\nworld"); err != nil || title != "Hello world" {
		t.Fatalf("GenerateTitleFromUserMessage = %q, %v", title, err)
	}
	if _, err := service.GenerateTitleFromUserMessage(context.Background(), user.ID, "   "); err == nil {
		t.Fatal("GenerateTitleFromUserMessage should fail on blank message")
	}

	if got := extractTitleFromMessage("<p>Hello</p>\nworld and everyone reading this message today"); got != "Hello world and everyone reading this..." {
		t.Fatalf("extractTitleFromMessage = %q", got)
	}
	if got := stripHTMLTags("<strong>Hello</strong> world"); got != "Hello world" {
		t.Fatalf("stripHTMLTags = %q", got)
	}
}

func TestConversationPersistenceHelpers(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	service := NewChatService(s, nil)

	conv, err := s.CreateConversation(user.ID, "")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, err := service.SaveMessage(user.ID, conv.ID, "user", "hello", nil); err != nil {
		t.Fatalf("SaveMessage user: %v", err)
	}
	if _, err := service.SaveMessage(user.ID, conv.ID, "assistant", "hi", []string{"d1"}); err != nil {
		t.Fatalf("SaveMessage assistant: %v", err)
	}

	history, err := service.GetConversationHistory(conv.ID, 10)
	if err != nil {
		t.Fatalf("GetConversationHistory: %v", err)
	}
	if len(history) != 2 || history[0].Role != "user" || history[1].Role != "assistant" {
		t.Fatalf("GetConversationHistory = %#v", history)
	}

	count, err := service.GetConversationMessageCount(conv.ID)
	if err != nil {
		t.Fatalf("GetConversationMessageCount: %v", err)
	}
	if count != 2 {
		t.Fatalf("GetConversationMessageCount = %d, want 2", count)
	}

	if err := service.UpdateConversationTitle(conv.ID, "A title"); err != nil {
		t.Fatalf("UpdateConversationTitle: %v", err)
	}
	updated, err := s.GetConversation(conv.ID, user.ID)
	if err != nil {
		t.Fatalf("GetConversation after update: %v", err)
	}
	if updated.Title != "A title" {
		t.Fatalf("updated title = %q, want A title", updated.Title)
	}
	if err := service.UpdateConversationTitle("missing", "nope"); err == nil {
		t.Fatal("UpdateConversationTitle should fail for missing conversation")
	}
}

func TestProcessStreamResponseWithTools(t *testing.T) {
	service := &ChatService{}
	writer := &mockStreamWriter{}
	fullResponse, toolCalls, err := service.processStreamResponseWithTools(strings.NewReader(strings.Join([]string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"Summary \",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"search_diaries\",\"arguments\":\"{\\\"start_date\\\":\\\"2024-01-01\\\"\"}}]}}]}",
		"data: {\"choices\":[{\"delta\":{\"content\":\"done\",\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\",\\\"end_date\\\":\\\"2024-01-31\\\"}\"}}]}}]}",
		"data: [DONE]",
	}, "\n")), writer)
	if err != nil {
		t.Fatalf("processStreamResponseWithTools: %v", err)
	}
	if fullResponse != "Summary done" {
		t.Fatalf("processStreamResponseWithTools fullResponse = %q", fullResponse)
	}
	if len(toolCalls) != 1 || toolCalls[0].Function.Name != "search_diaries" || !strings.Contains(toolCalls[0].Function.Arguments, `"end_date":"2024-01-31"`) {
		t.Fatalf("processStreamResponseWithTools toolCalls = %#v", toolCalls)
	}
}

func TestStreamChatWithToolCall(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	service := NewChatService(s, nil)
	configureAISettings(t, s, user.ID)

	conv, err := s.CreateConversation(user.ID, "")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	diary, err := s.InsertImportedDiary(user.ID, "", "2024-01-01", "First diary", 4, nil, nil, "sunny", nil, "", 0, 0)
	if err != nil {
		t.Fatalf("InsertImportedDiary: %v", err)
	}

	callCount := 0
	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/chat/completions" {
			return response(http.StatusNotFound, "not found"), nil
		}
		callCount++
		var payload ChatRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode chat request: %v", err)
		}
		if callCount == 1 {
			if len(payload.Tools) == 0 {
				t.Fatal("first chat request should include tools")
			}
			return response(http.StatusOK, strings.Join([]string{
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"search_diaries\",\"arguments\":\"{\\\"start_date\\\":\\\"2024-01-01\\\",\\\"end_date\\\":\\\"2024-01-01\\\",\\\"limit\\\":5}\"}}]}}]}",
				"data: [DONE]",
			}, "\n")), nil
		}
		if len(payload.Tools) == 0 {
			t.Fatal("tool rounds should keep tools available")
		}
		return response(http.StatusOK, strings.Join([]string{
			"data: {\"choices\":[{\"delta\":{\"content\":\"Summary\"}}]}",
			"data: {\"choices\":[{\"delta\":{\"content\":\" ready\"}}]}",
			"data: [DONE]",
		}, "\n")), nil
	})

	writer := &mockStreamWriter{}
	fullResponse, referencedDiaries, err := service.StreamChat(context.Background(), user.ID, conv.ID, "Summarize my day", writer)
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if fullResponse != "Summary ready" {
		t.Fatalf("StreamChat fullResponse = %q, want Summary ready", fullResponse)
	}
	if len(referencedDiaries) != 1 || referencedDiaries[0] != diary.ID {
		t.Fatalf("StreamChat referencedDiaries = %#v", referencedDiaries)
	}
	if callCount != 2 {
		t.Fatalf("StreamChat callCount = %d, want 2", callCount)
	}
	if !strings.Contains(writer.String(), `"content":"Summary"`) {
		t.Fatalf("StreamChat writer = %q", writer.String())
	}
}

func TestSearchAndQueryRelevantDiariesEdges(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	vectorDB, err := embedding.NewVectorDB(t.TempDir())
	if err != nil {
		t.Fatalf("NewVectorDB: %v", err)
	}
	embeddingService := embedding.NewEmbeddingService(s, vectorDB)
	service := NewChatService(s, embeddingService)

	for key, value := range map[string]any{
		"ai.enabled":         true,
		"ai.api_key":         "test-key",
		"ai.base_url":        "https://mock.local/",
		"ai.embedding_model": "embed-model",
	} {
		if err := s.SetSetting(user.ID, key, value, false); err != nil {
			t.Fatalf("SetSetting %s: %v", key, err)
		}
	}

	for i := 0; i < 12; i++ {
		if _, err := s.InsertImportedDiary(user.ID, "", fmt.Sprintf("2024-02-%02d", i+1), "sunny topic", 0, nil, nil, "", nil, "", 0, 0); err != nil {
			t.Fatalf("InsertImportedDiary %d: %v", i, err)
		}
	}

	results, err := service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{Limit: 0})
	if err != nil {
		t.Fatalf("SearchDiariesByDateRange default limit: %v", err)
	}
	if len(results) != 10 {
		t.Fatalf("default-limited results = %d, want 10", len(results))
	}

	results, err = service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{Limit: 500})
	if err != nil {
		t.Fatalf("SearchDiariesByDateRange capped limit: %v", err)
	}
	if len(results) != 12 {
		t.Fatalf("capped results = %d, want all 12 under cap", len(results))
	}

	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		return response(http.StatusOK, `{"data":[{"embedding":[1,0]}]}`), nil
	})
	if _, err := embeddingService.BuildAllVectors(context.Background(), user.ID); err != nil {
		t.Fatalf("BuildAllVectors: %v", err)
	}

	results, err = service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{Query: "sunny", Limit: 3})
	if err != nil {
		t.Fatalf("SearchDiariesByDateRange semantic: %v", err)
	}
	if len(results) == 0 || len(results) > 3 {
		t.Fatalf("semantic filtered results = %d, want 1..3", len(results))
	}

	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		return response(http.StatusBadGateway, "embedding down"), nil
	})
	results, err = service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{Query: "sunny", Limit: 3})
	if err != nil {
		t.Fatalf("SearchDiariesByDateRange semantic failure fallback: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("semantic failure fallback results = %d, want date results", len(results))
	}

	if _, err := service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{}); err != nil {
		t.Fatalf("SearchDiariesByDateRange before close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if _, err := service.SearchDiariesByDateRange(context.Background(), user.ID, SearchDiariesArgs{}); err == nil || !strings.Contains(err.Error(), "failed to fetch diaries") {
		t.Fatalf("SearchDiariesByDateRange closed-store error = %v", err)
	}
}

func TestChatAPIErrorBranches(t *testing.T) {
	service := &ChatService{}
	writer := &mockStreamWriter{}
	messages := []ChatMessage{{Role: "user", Content: "hello"}}

	if _, _, err := service.callAPIWithTools(context.Background(), "://bad", "key", "model", messages, nil, writer); err == nil || !strings.Contains(err.Error(), "failed to create request") {
		t.Fatalf("callAPIWithTools create request error = %v", err)
	}

	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		return nil, errors.New("network down")
	})
	if _, _, err := service.callAPIWithTools(context.Background(), "https://mock.local", "key", "model", messages, nil, writer); err == nil || !strings.Contains(err.Error(), "failed to send request") {
		t.Fatalf("callAPIWithTools send error = %v", err)
	}

	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		return response(http.StatusTeapot, "short and stout"), nil
	})
	if _, _, err := service.callAPIWithTools(context.Background(), "https://mock.local", "key", "model", messages, nil, writer); err == nil || !strings.Contains(err.Error(), "API returned status 418") {
		t.Fatalf("callAPIWithTools status error = %v", err)
	}
}

func TestStreamChatConfigurationAndAPIErrors(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	service := NewChatService(s, nil)
	writer := &mockStreamWriter{}

	if _, _, err := service.StreamChat(context.Background(), user.ID, "missing", "hello", writer); err == nil || !strings.Contains(err.Error(), "AI API key not configured") {
		t.Fatalf("StreamChat missing api key error = %v", err)
	}
	if err := s.SetSetting(user.ID, "ai.api_key", "test-key", false); err != nil {
		t.Fatalf("SetSetting ai.api_key: %v", err)
	}
	if _, _, err := service.StreamChat(context.Background(), user.ID, "missing", "hello", writer); err == nil || !strings.Contains(err.Error(), "AI base URL not configured") {
		t.Fatalf("StreamChat missing base URL error = %v", err)
	}
	if err := s.SetSetting(user.ID, "ai.base_url", "https://mock.local", false); err != nil {
		t.Fatalf("SetSetting ai.base_url: %v", err)
	}
	if _, _, err := service.StreamChat(context.Background(), user.ID, "missing", "hello", writer); err == nil || !strings.Contains(err.Error(), "chat model not configured") {
		t.Fatalf("StreamChat missing model error = %v", err)
	}
	if err := s.SetSetting(user.ID, "ai.chat_model", "chat-model", false); err != nil {
		t.Fatalf("SetSetting ai.chat_model: %v", err)
	}

	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		return response(http.StatusInternalServerError, "boom"), nil
	})
	if _, _, err := service.StreamChat(context.Background(), user.ID, "missing", "hello", writer); err == nil || !strings.Contains(err.Error(), "API returned status 500") {
		t.Fatalf("StreamChat API error = %v", err)
	}
}

func TestSaveMessageAndHistoryErrors(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	service := NewChatService(s, nil)

	if _, err := service.SaveMessage(user.ID, "missing-conversation", "user", "hello", nil); err == nil || !strings.Contains(err.Error(), "failed to save message") {
		t.Fatalf("SaveMessage missing conversation error = %v", err)
	}

	conv, err := s.CreateConversation(user.ID, "test")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, err := service.SaveMessage("missing-user", conv.ID, "user", "hello", nil); err == nil || !strings.Contains(err.Error(), "failed to save message") {
		t.Fatalf("SaveMessage missing user error = %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	if _, err := service.GetConversationHistory(conv.ID, 10); err == nil || !strings.Contains(err.Error(), "failed to fetch messages") {
		t.Fatalf("GetConversationHistory closed-store error = %v", err)
	}
}

func TestUpdateConversationTitleErrors(t *testing.T) {
	s := newTestStore(t)
	service := NewChatService(s, nil)

	if err := service.UpdateConversationTitle("missing", "title"); err == nil || !strings.Contains(err.Error(), "failed to find conversation") {
		t.Fatalf("UpdateConversationTitle missing conv error = %v", err)
	}

	user := newTestUser(t, s)
	conv, err := s.CreateConversation(user.ID, "test")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if err := service.UpdateConversationTitle(conv.ID, "new title"); err != nil {
		t.Fatalf("UpdateConversationTitle success: %v", err)
	}
}

func TestFormatDiariesForContextWeekdayParse(t *testing.T) {
	service := &ChatService{}
	result := service.formatDiariesForContext([]embedding.DiarySearchResult{
		{ID: "d1", Date: "2024-06-01", Content: "test", Mood: 4, Weather: "sunny"},
	})
	if !strings.Contains(result, "Saturday") {
		t.Fatalf("formatDiariesForContext weekday missing: %s", result)
	}
}

func TestChatServiceNew(t *testing.T) {
	s := newTestStore(t)
	service := NewChatService(s, nil)
	if service == nil {
		t.Fatal("NewChatService should return non-nil")
	}
}

func TestFormatDiariesForContextEmpty(t *testing.T) {
	service := &ChatService{}
	got := service.formatDiariesForContext(nil)
	if got != "No diary entries found for the specified criteria." {
		t.Fatalf("formatDiariesForContext nil = %q", got)
	}
	got = service.formatDiariesForContext([]embedding.DiarySearchResult{})
	if got != "No diary entries found for the specified criteria." {
		t.Fatalf("formatDiariesForContext empty = %q", got)
	}
}

func TestUpdateConversationTitleNotFound(t *testing.T) {
	s := newTestStore(t)
	service := NewChatService(s, nil)
	err := service.UpdateConversationTitle("nonexistent-id", "title")
	if err == nil || !strings.Contains(err.Error(), "failed to find conversation") {
		t.Fatalf("UpdateConversationTitle nonexistent = %v", err)
	}
}

func TestChatRequestTimeoutAndCancellation(t *testing.T) {
	s := newTestStore(t)
	user := newTestUser(t, s)
	service := NewChatService(s, nil)
	configureAISettings(t, s, user.ID)

	if got := (&ChatService{}).getRequestTimeout(user.ID); got != defaultAIRequestTimeout {
		t.Fatalf("nil configService timeout = %v, want %v", got, defaultAIRequestTimeout)
	}
	if got := service.getRequestTimeout(user.ID); got != 300*time.Second {
		t.Fatalf("default timeout = %v, want 300s", got)
	}
	if err := s.SetSetting(user.ID, "ai.request_timeout_seconds", 900, false); err != nil {
		t.Fatalf("SetSetting timeout: %v", err)
	}
	if got := service.getRequestTimeout(user.ID); got != 900*time.Second {
		t.Fatalf("custom timeout = %v, want 900s", got)
	}

	conv, err := s.CreateConversation(user.ID, "Timeout test")
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	var seenStreamRemaining, seenTitleRemaining time.Duration
	withMockTransport(t, func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok {
			t.Fatal("expected deadline on outgoing AI request context")
		}
		var payload map[string]any
		_ = json.NewDecoder(req.Body).Decode(&payload)
		if stream, _ := payload["stream"].(bool); stream {
			seenStreamRemaining = time.Until(deadline)
			return response(http.StatusOK, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\ndata: [DONE]\n"), nil
		}
		seenTitleRemaining = time.Until(deadline)
		return response(http.StatusOK, `{"choices":[{"message":{"content":"Custom Title"}}]}`), nil
	})

	if _, _, err := service.StreamChatWithOptions(context.Background(), user.ID, conv.ID, "hello", &mockStreamWriter{}, ChatOptions{Scope: "none"}); err != nil {
		t.Fatalf("StreamChatWithOptions: %v", err)
	}
	if seenStreamRemaining < 850*time.Second || seenStreamRemaining > 910*time.Second {
		t.Fatalf("StreamChatWithOptions deadline remaining = %v, want ~900s", seenStreamRemaining)
	}

	if _, err := service.GenerateTitle(context.Background(), user.ID, "hello", "ok"); err != nil {
		t.Fatalf("GenerateTitle: %v", err)
	}
	if seenTitleRemaining < 850*time.Second || seenTitleRemaining > 910*time.Second {
		t.Fatalf("GenerateTitle deadline remaining = %v, want ~900s", seenTitleRemaining)
	}

	// Pre-canceled context exits immediately with context.Canceled.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := service.StreamChatWithOptions(canceledCtx, user.ID, conv.ID, "hello", &mockStreamWriter{}, ChatOptions{Scope: "none"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled StreamChatWithOptions err = %v, want context.Canceled", err)
	}
}
