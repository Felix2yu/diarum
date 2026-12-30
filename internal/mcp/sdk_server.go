package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	mcp "github.com/songtianlun/diarum/internal/mcp/toolkit"
)

// 本文件把本仓的工具/提示词声明接到官方 MCP SDK（github.com/modelcontextprotocol/go-sdk）：
//   - 协议帧、initialize / tools/list / tools/call / prompts/get 与传输全部交给 SDK；
//   - 这里只做定义转换、请求参数解包与结果转换，保持 45 个工具与 5 个提示词的
//     业务实现（mcp.go）不变。

// toolAccess 描述工具的读写属性，用于生成 tools/list 中的 annotations。
// 缺失记录按写工具处理（失败关闭的精神：宁可让客户端更谨慎，也不误标只读）。
type toolAccess struct {
	readOnly    bool
	destructive bool
}

var toolAccessTable = map[string]toolAccess{
	// 只读工具
	"get_diary":                  {readOnly: true},
	"list_recent_diaries":        {readOnly: true},
	"on_this_day":                {readOnly: true},
	"random_diary":               {readOnly: true},
	"get_diaries_by_ids":         {readOnly: true},
	"has_diary_content":          {readOnly: true},
	"list_diaries_by_tag":        {readOnly: true},
	"search_diaries":             {readOnly: true},
	"get_tags":                   {readOnly: true},
	"get_stats":                  {readOnly: true},
	"get_weather":                {readOnly: true},
	"list_diaries":               {readOnly: true},
	"transcribe_audio":           {readOnly: true},
	"get_period_analysis":        {readOnly: true},
	"list_period_analyses":       {readOnly: true},
	"vector_stats":               {readOnly: true},
	"list_conversations":         {readOnly: true},
	"get_conversation":           {readOnly: true},
	"list_conversation_messages": {readOnly: true},
	"get_settings":               {readOnly: true},
	"get_setting":                {readOnly: true},
	"list_backups":               {readOnly: true},
	"get_backup":                 {readOnly: true},

	// 写工具
	"create_diary":             {},
	"upsert_diary":             {},
	"delete_diary":             {destructive: true},
	"upsert_diary_weather":     {},
	"weather_backfill":         {},
	"update_diary":             {},
	"batch_update_diaries":     {},
	"batch_create_diaries":     {},
	"batch_delete_diaries":     {destructive: true},
	"polish_diary":             {},
	"correct_voice_diary":      {},
	"generate_period_analysis": {},
	"save_period_analysis":     {},
	"build_vectors":            {},
	"create_conversation":      {},
	"update_conversation":      {},
	"delete_conversation":      {destructive: true},
	"chat":                     {},
	"set_setting":              {},
	"delete_setting":           {destructive: true},
	"trigger_backup":           {},
	"delete_backup":            {destructive: true},
}

// registeredTool 已注册工具：保留原始 handler，供测试直接调用。
type registeredTool struct {
	Handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)
}

// registeredPrompt 已注册提示词：保留原始 handler，供测试直接调用。
type registeredPrompt struct {
	Handler mcp.PromptHandler
}

// mcpServer 工具/提示词注册表 + 官方 SDK Server。
type mcpServer struct {
	sdk *sdk.Server

	mu      sync.RWMutex
	tools   map[string]*registeredTool
	prompts map[string]*registeredPrompt
}

func newMCPServer() *mcpServer {
	srv := sdk.NewServer(
		&sdk.Implementation{Name: "diarum", Version: "1.0.0"},
		&sdk.ServerOptions{
			Capabilities: &sdk.ServerCapabilities{
				Tools:   &sdk.ToolCapabilities{ListChanged: true},
				Prompts: &sdk.PromptCapabilities{},
				Logging: &sdk.LoggingCapabilities{},
			},
		},
	)
	return &mcpServer{
		sdk:     srv,
		tools:   make(map[string]*registeredTool),
		prompts: make(map[string]*registeredPrompt),
	}
}

// AddTool 注册工具到注册表与官方 SDK Server。
func (m *mcpServer) AddTool(tool mcp.Tool, handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)) {
	m.mu.Lock()
	m.tools[tool.Name] = &registeredTool{Handler: handler}
	m.mu.Unlock()

	access, ok := toolAccessTable[tool.Name]
	if !ok {
		// 未登记的工具按写处理（失败关闭）
		access = toolAccess{}
	}
	ann := &sdk.ToolAnnotations{
		ReadOnlyHint: access.readOnly,
		OpenWorldHint: func() *bool {
			v := false
			return &v
		}(),
	}
	if !access.readOnly {
		d := access.destructive
		ann.DestructiveHint = &d
	}

	m.sdk.AddTool(&sdk.Tool{
		Name:        tool.Name,
		Description: tool.Description,
		InputSchema: tool.InputSchema,
		Annotations: ann,
	}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		args := map[string]any{}
		if raw := req.Params.Arguments; len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
		}
		treq := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: req.Params.Name, Arguments: args}}
		res, err := handler(ctx, treq)
		if err != nil {
			return nil, err
		}
		return toSDKResult(res), nil
	})
}

// GetTool 按名称取已注册工具（测试辅助）。
func (m *mcpServer) GetTool(name string) *registeredTool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tools[name]
}

// ToolNames 返回已注册工具名（测试辅助）。
func (m *mcpServer) ToolNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.tools))
	for name := range m.tools {
		out = append(out, name)
	}
	return out
}

// AddPrompt 注册提示词到注册表与官方 SDK Server。
func (m *mcpServer) AddPrompt(prompt mcp.Prompt, handler mcp.PromptHandler) {
	m.mu.Lock()
	m.prompts[prompt.Name] = &registeredPrompt{Handler: handler}
	m.mu.Unlock()

	args := make([]*sdk.PromptArgument, 0, len(prompt.Arguments))
	for _, a := range prompt.Arguments {
		args = append(args, &sdk.PromptArgument{
			Name:        a.Name,
			Description: a.Description,
			Required:    a.Required,
		})
	}
	m.sdk.AddPrompt(&sdk.Prompt{
		Name:        prompt.Name,
		Description: prompt.Description,
		Arguments:   args,
	}, func(ctx context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
		preq := mcp.GetPromptRequest{Params: mcp.GetPromptParams{
			Name:      req.Params.Name,
			Arguments: req.Params.Arguments,
		}}
		res, err := handler(ctx, preq)
		if err != nil {
			return nil, err
		}
		return toSDKPromptResult(res), nil
	})
}

// ListPrompts 返回已注册提示词（测试辅助）。
func (m *mcpServer) ListPrompts() map[string]*registeredPrompt {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]*registeredPrompt, len(m.prompts))
	for k, v := range m.prompts {
		out[k] = v
	}
	return out
}

func toSDKResult(res *mcp.CallToolResult) *sdk.CallToolResult {
	if res == nil {
		return &sdk.CallToolResult{}
	}
	out := &sdk.CallToolResult{
		IsError:           res.IsError,
		StructuredContent: res.StructuredContent,
	}
	for _, c := range res.Content {
		switch tc := c.(type) {
		case mcp.TextContent:
			out.Content = append(out.Content, &sdk.TextContent{Text: tc.Text})
		case *mcp.TextContent:
			out.Content = append(out.Content, &sdk.TextContent{Text: tc.Text})
		case string:
			out.Content = append(out.Content, &sdk.TextContent{Text: tc})
		default:
			out.Content = append(out.Content, &sdk.TextContent{Text: fmt.Sprintf("%v", tc)})
		}
	}
	if out.Content == nil {
		out.Content = []sdk.Content{}
	}
	return out
}

func toSDKPromptResult(res *mcp.GetPromptResult) *sdk.GetPromptResult {
	if res == nil {
		return &sdk.GetPromptResult{Messages: []*sdk.PromptMessage{}}
	}
	out := &sdk.GetPromptResult{
		Description: res.Description,
		Messages:    make([]*sdk.PromptMessage, 0, len(res.Messages)),
	}
	for _, msg := range res.Messages {
		text := ""
		switch c := msg.Content.(type) {
		case mcp.TextContent:
			text = c.Text
		case *mcp.TextContent:
			text = c.Text
		case string:
			text = c
		default:
			text = fmt.Sprintf("%v", c)
		}
		out.Messages = append(out.Messages, &sdk.PromptMessage{
			Role:    sdk.Role(msg.Role),
			Content: &sdk.TextContent{Text: text},
		})
	}
	return out
}

// streamableHTTPHandler 返回无状态 Streamable HTTP 处理器。
// 鉴权由外层 echo 中间件（newMCPAuth）强制 Bearer 令牌完成，
// 因此这里关闭 SDK 的环回 Host 保护（反代到 127.0.0.1 时 Host 可能非本机）。
func (s *Server) streamableHTTPHandler() http.Handler {
	return sdk.NewStreamableHTTPHandler(
		func(*http.Request) *sdk.Server { return s.mcpServer.sdk },
		&sdk.StreamableHTTPOptions{
			Stateless:                  true,
			JSONResponse:               true,
			DisableLocalhostProtection: true,
		},
	)
}
