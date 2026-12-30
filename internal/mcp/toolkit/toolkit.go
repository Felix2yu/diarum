// Package toolkit 提供 Diarum MCP 工具/提示词的声明与请求读取辅助。
//
// 它不是 MCP 协议实现：协议帧、工具调用、提示词读取与传输全部由官方 SDK
// github.com/modelcontextprotocol/go-sdk 完成（见 internal/mcp/sdk_server.go）。
// 这里只保留各工具声明处使用的轻量构造器（NewTool / WithString / ...）与
// 请求参数读取辅助（GetString / BindArguments / ...），避免 45 个工具的声明
// 与参数解析代码被整体重写。
package toolkit

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// ==================== 工具定义 ====================

// Tool 工具定义。InputSchema 直接作为 tools/list 的 inputSchema 下发。
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// ToolOption 工具级选项
type ToolOption func(*Tool)

// PropertyOption 单个入参属性的选项
type PropertyOption func(p *property)

type property struct {
	name     string
	schema   map[string]any
	required bool
}

// NewTool 创建一个 inputSchema 为 object 的工具
func NewTool(name string, opts ...ToolOption) Tool {
	t := Tool{
		Name: name,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}
	for _, o := range opts {
		o(&t)
	}
	return t
}

// WithDescription 设置工具描述
func WithDescription(desc string) ToolOption {
	return func(t *Tool) { t.Description = desc }
}

// Description 设置属性描述
func Description(desc string) PropertyOption {
	return func(p *property) { p.schema["description"] = desc }
}

// Required 标记属性必填
func Required() PropertyOption {
	return func(p *property) { p.required = true }
}

// WithStringItems 为数组属性设置 string 元素类型
func WithStringItems() PropertyOption {
	return func(p *property) { p.schema["items"] = map[string]any{"type": "string"} }
}

// Items 为数组属性设置自定义元素 schema
func Items(items any) PropertyOption {
	return func(p *property) { p.schema["items"] = items }
}

// Properties 为对象属性设置子属性
func Properties(props map[string]any) PropertyOption {
	return func(p *property) { p.schema["properties"] = props }
}

func (t *Tool) addProperty(name, typ string, opts []PropertyOption) {
	p := &property{name: name, schema: map[string]any{"type": typ}}
	for _, o := range opts {
		o(p)
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		t.InputSchema["properties"] = props
	}
	props[name] = p.schema
	if p.required {
		req, _ := t.InputSchema["required"].([]string)
		t.InputSchema["required"] = append(req, name)
	}
}

func WithString(name string, opts ...PropertyOption) ToolOption {
	return func(t *Tool) { t.addProperty(name, "string", opts) }
}

func WithNumber(name string, opts ...PropertyOption) ToolOption {
	return func(t *Tool) { t.addProperty(name, "number", opts) }
}

func WithBoolean(name string, opts ...PropertyOption) ToolOption {
	return func(t *Tool) { t.addProperty(name, "boolean", opts) }
}

func WithArray(name string, opts ...PropertyOption) ToolOption {
	return func(t *Tool) { t.addProperty(name, "array", opts) }
}

func WithObject(name string, opts ...PropertyOption) ToolOption {
	return func(t *Tool) { t.addProperty(name, "object", opts) }
}

// ==================== 工具调用与结果 ====================

// CallToolParams 工具调用参数
type CallToolParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// CallToolRequest 工具调用请求
type CallToolRequest struct {
	Params CallToolParams
}

// GetArguments 返回全部参数
func (r CallToolRequest) GetArguments() map[string]any {
	if r.Params.Arguments == nil {
		return map[string]any{}
	}
	return r.Params.Arguments
}

// GetString 取字符串参数；数字、布尔会转成字符串，缺失返回默认值。
func (r CallToolRequest) GetString(key, defaultVal string) string {
	v, ok := r.Params.Arguments[key]
	if !ok || v == nil {
		return defaultVal
	}
	switch s := v.(type) {
	case string:
		return s
	case float64:
		if s == float64(int64(s)) {
			return strconv.FormatInt(int64(s), 10)
		}
		return strconv.FormatFloat(s, 'f', -1, 64)
	case int:
		return strconv.Itoa(s)
	case int64:
		return strconv.FormatInt(s, 10)
	case json.Number:
		return s.String()
	case bool:
		return strconv.FormatBool(s)
	default:
		return fmt.Sprintf("%v", s)
	}
}

// GetFloat 取浮点参数（数字或可解析的字符串）。
func (r CallToolRequest) GetFloat(key string, defaultVal float64) float64 {
	v, ok := r.Params.Arguments[key]
	if !ok || v == nil {
		return defaultVal
	}
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f
		}
	}
	return defaultVal
}

// GetInt 取整数参数。
func (r CallToolRequest) GetInt(key string, defaultVal int) int {
	v, ok := r.Params.Arguments[key]
	if !ok || v == nil {
		return defaultVal
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i
		}
	}
	return defaultVal
}

// GetBool 取布尔参数。
func (r CallToolRequest) GetBool(key string, defaultVal bool) bool {
	v, ok := r.Params.Arguments[key]
	if !ok || v == nil {
		return defaultVal
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		if parsed, err := strconv.ParseBool(strings.TrimSpace(b)); err == nil {
			return parsed
		}
	case float64:
		return b != 0
	case int:
		return b != 0
	}
	return defaultVal
}

// GetStringSlice 取字符串数组参数。
func (r CallToolRequest) GetStringSlice(key string, defaultVal []string) []string {
	v, ok := r.Params.Arguments[key]
	if !ok || v == nil {
		return defaultVal
	}
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				out = append(out, s)
			} else if item != nil {
				out = append(out, fmt.Sprintf("%v", item))
			}
		}
		return out
	case string:
		if arr == "" {
			return defaultVal
		}
		return []string{arr}
	}
	return defaultVal
}

// BindArguments 将参数对象按 JSON 字段绑定到结构体。
func (r CallToolRequest) BindArguments(target any) error {
	args := r.Params.Arguments
	if args == nil {
		args = map[string]any{}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, target)
}

// Content 返回内容块（当前只有文本内容）
type Content interface{}

// TextContent 文本内容块
type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// NewTextContent 创建文本内容块
func NewTextContent(text string) TextContent {
	return TextContent{Type: "text", Text: text}
}

// CallToolResult 工具调用结果
type CallToolResult struct {
	Content           []Content `json:"content"`
	IsError           bool      `json:"isError,omitempty"`
	StructuredContent any       `json:"structuredContent,omitempty"`
}

// NewToolResultText 文本成功结果
func NewToolResultText(text string) *CallToolResult {
	return &CallToolResult{Content: []Content{TextContent{Type: "text", Text: text}}}
}

// NewToolResultError 工具级错误结果（isError=true）
func NewToolResultError(text string) *CallToolResult {
	return &CallToolResult{
		Content: []Content{TextContent{Type: "text", Text: text}},
		IsError: true,
	}
}

// ==================== 提示词 ====================

// Prompt 提示词定义
type Prompt struct {
	Name        string
	Description string
	Arguments   []PromptArgument
}

// PromptArgument 提示词参数
type PromptArgument struct {
	Name        string
	Description string
	Required    bool
}

// PromptOption 提示词级选项
type PromptOption func(*Prompt)

// ArgumentOption 提示词参数选项
type ArgumentOption func(*PromptArgument)

// NewPrompt 创建提示词
func NewPrompt(name string, opts ...PromptOption) Prompt {
	p := Prompt{Name: name}
	for _, o := range opts {
		o(&p)
	}
	return p
}

// WithPromptDescription 设置提示词描述
func WithPromptDescription(desc string) PromptOption {
	return func(p *Prompt) { p.Description = desc }
}

// ArgumentDescription 设置提示词参数描述
func ArgumentDescription(desc string) ArgumentOption {
	return func(a *PromptArgument) { a.Description = desc }
}

// RequiredArgument 标记提示词参数必填
func RequiredArgument() ArgumentOption {
	return func(a *PromptArgument) { a.Required = true }
}

// WithArgument 声明提示词参数
func WithArgument(name string, opts ...ArgumentOption) PromptOption {
	return func(p *Prompt) {
		a := PromptArgument{Name: name}
		for _, o := range opts {
			o(&a)
		}
		p.Arguments = append(p.Arguments, a)
	}
}

// Role 提示词消息角色
type Role string

const RoleUser Role = "user"

// PromptMessage 提示词消息
type PromptMessage struct {
	Role    Role
	Content Content
}

// NewPromptMessage 创建提示词消息
func NewPromptMessage(role Role, content Content) PromptMessage {
	return PromptMessage{Role: role, Content: content}
}

// GetPromptParams 获取提示词参数
type GetPromptParams struct {
	Name      string
	Arguments map[string]string
}

// GetPromptRequest 获取提示词请求
type GetPromptRequest struct {
	Params GetPromptParams
}

// GetPromptResult 获取提示词结果
type GetPromptResult struct {
	Description string
	Messages    []PromptMessage
}

// PromptHandler 提示词处理函数
type PromptHandler func(ctx context.Context, req GetPromptRequest) (*GetPromptResult, error)
