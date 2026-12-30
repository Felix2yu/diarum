package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectInMemory(t *testing.T, svr *Server) *sdk.ClientSession {
	t.Helper()
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	if _, err := svr.mcpServer.sdk.Connect(context.Background(), serverTransport, nil); err != nil {
		t.Fatalf("server Connect: %v", err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "diarum-test", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestSDKToolsListExactAndAnnotations(t *testing.T) {
	svr, _, _, cleanup := newTestServer(t)
	defer cleanup()

	cs := connectInMemory(t, svr)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	got := make([]string, 0, len(res.Tools))
	gotSet := map[string]bool{}
	for _, tl := range res.Tools {
		got = append(got, tl.Name)
		gotSet[tl.Name] = true
		if tl.Annotations == nil {
			t.Errorf("%s: annotations 缺失", tl.Name)
			continue
		}
		access, ok := toolAccessTable[tl.Name]
		if !ok {
			t.Errorf("%s: 未在 toolAccessTable 登记读写属性", tl.Name)
			continue
		}
		if tl.Annotations.ReadOnlyHint != access.readOnly {
			t.Errorf("%s: readOnlyHint=%v, want %v", tl.Name, tl.Annotations.ReadOnlyHint, access.readOnly)
		}
		if tl.Description == "" {
			t.Errorf("%s: description 为空", tl.Name)
		}
	}
	want := make([]string, 0, len(toolAccessTable))
	for name := range toolAccessTable {
		want = append(want, name)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("tools mismatch:\n got=%v\nwant=%v", got, want)
	}
	if len(gotSet) != 45 {
		t.Fatalf("tools = %d, want 45", len(gotSet))
	}
}

func TestSDKPromptsListAndGet(t *testing.T) {
	svr, _, _, cleanup := newTestServer(t)
	defer cleanup()

	cs := connectInMemory(t, svr)
	ctx := context.Background()
	res, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}
	got := make([]string, 0, len(res.Prompts))
	for _, p := range res.Prompts {
		got = append(got, p.Name)
		if p.Description == "" && p.Name != "" {
			// 5 个预设提示词都带描述
			t.Errorf("%s: description 为空", p.Name)
		}
	}
	sort.Strings(got)
	want := []string{"analyze_period", "chat_about_diary", "mood_review", "today_summary", "write_diary"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("prompts = %v, want %v", got, want)
	}

	pr, err := cs.GetPrompt(ctx, &sdk.GetPromptParams{
		Name:      "write_diary",
		Arguments: map[string]string{"date": "2026-09-17", "topic": "测试主题"},
	})
	if err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	if len(pr.Messages) == 0 {
		t.Fatal("prompt has no messages")
	}
	tc, ok := pr.Messages[0].Content.(*sdk.TextContent)
	if !ok {
		t.Fatalf("message content type = %T", pr.Messages[0].Content)
	}
	for _, sub := range []string{"2026-09-17", "测试主题", "create_diary"} {
		if !strings.Contains(tc.Text, sub) {
			t.Errorf("prompt text missing %q: %s", sub, tc.Text)
		}
	}
}

func TestSDKHTTPStateless(t *testing.T) {
	svr, _, uid, cleanup := newTestServer(t)
	defer cleanup()
	h := svr.GetStreamableHTTPServer()

	do := func(body string, withUser bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if withUser {
			req = req.WithContext(context.WithValue(req.Context(), UserIDKey, uid))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	w := do(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, false)
	if w.Code != http.StatusOK {
		t.Fatalf("initialize status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Mcp-Session-Id") != "" {
		t.Error("无状态模式不应返回 Mcp-Session-Id")
	}
	if !strings.Contains(w.Body.String(), `"protocolVersion":"2025-06-18"`) {
		t.Errorf("initialize 响应缺少协议版本: %s", w.Body.String())
	}

	w = do(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, false)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("tools/list status=%d ct=%s", w.Code, w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Body.String(), `"create_diary"`) || !strings.Contains(w.Body.String(), `"search_diaries"`) {
		t.Errorf("tools/list 响应异常: %s", w.Body.String())
	}

	// 带用户身份的工具调用（中间件注入 UserIDKey）
	w = do(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_recent_diaries","arguments":{"limit":3}}}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/call status=%d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v body=%s", err, w.Body.String())
	}
	if env.Error != nil || env.Result.IsError {
		t.Fatalf("list_recent_diaries 失败: %s", w.Body.String())
	}
	if len(env.Result.Content) == 0 || env.Result.Content[0].Type != "text" {
		t.Fatalf("content 异常: %s", w.Body.String())
	}

	// 缺少用户身份时由工具层拒绝（鉴权中间件在真实部署中会先拦截）
	w = do(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_recent_diaries","arguments":{}}}`, false)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "Authentication required") {
		t.Fatalf("缺少身份应返回工具级错误: status=%d body=%s", w.Code, w.Body.String())
	}

	// 无状态模式 GET 返回 405
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	gw := httptest.NewRecorder()
	h.ServeHTTP(gw, req)
	if gw.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 无状态模式应 405，got %d", gw.Code)
	}
}
