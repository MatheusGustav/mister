// Package anthropic implements provider.Provider on top of the Anthropic API.
package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"

	"github.com/MatheusGustav/mister/internal/provider"
)

const (
	Name      = "anthropic"
	APIKeyEnv = "ANTHROPIC_API_KEY"
)

// ErrNoAPIKey is returned when the API key is not in the environment.
var ErrNoAPIKey = errors.New("falta a chave da API: defina a variável de ambiente " + APIKeyEnv)

// A streamed answer that goes quiet this long is given up. The API sends
// events, pings included, every few seconds while it works, so silence means
// a connection that hung without closing: without this limit the agent would
// wait forever, holding its place among the threads. The limit is on silence,
// not on the whole answer, which may rightly take long.
const (
	stallTimeout = 2 * time.Minute
	// stallAttempts counts the first try: a hung answer is tried once more.
	stallAttempts = 2
)

// ErrStalled is the error of an answer that stopped arriving.
var ErrStalled = errors.New("a API parou de mandar a resposta")

type Client struct {
	api sdk.Client
	// stall overrides stallTimeout; zero keeps it.
	stall time.Duration
}

// New builds a client that reads the key from ANTHROPIC_API_KEY.
func New() (*Client, error) {
	if os.Getenv(APIKeyEnv) == "" {
		return nil, ErrNoAPIKey
	}
	return NewWithOptions(), nil
}

// NewWithOptions builds a client with explicit SDK options.
func NewWithOptions(opts ...option.RequestOption) *Client {
	return &Client{api: sdk.NewClient(opts...)}
}

func (c *Client) Name() string { return Name }

func (c *Client) Capabilities() provider.Capabilities {
	return provider.Capabilities{NativeWebSearch: true}
}

// DropReasoning removes the thinking blocks of a message this provider wrote.
// The API refuses them once the system prompt or the tools are no longer the
// ones they were produced with.
func (c *Client) DropReasoning(m provider.Message) provider.Message {
	if m.Provider != Name {
		return m
	}
	kept := make([]provider.Block, 0, len(m.Blocks))
	for _, b := range m.Blocks {
		if b.Type == provider.BlockOpaque && isThinking(b.Raw) {
			continue
		}
		kept = append(kept, b)
	}
	m.Blocks = kept
	return m
}

// ListModels returns the models the key may call, every page of them. Retired
// models stay out: the API refuses requests to them.
func (c *Client) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	pages := c.api.Beta.Models.ListAutoPaging(ctx, sdk.BetaModelListParams{})
	var out []provider.ModelInfo
	for pages.Next() {
		m := pages.Current()
		if m.Lifecycle == sdk.BetaModelInfoLifecycleRetired {
			continue
		}
		out = append(out, modelInfo(m))
	}
	if err := pages.Err(); err != nil {
		return nil, describeError(err)
	}
	return out, nil
}

func modelInfo(m sdk.BetaModelInfo) provider.ModelInfo {
	effort := m.Capabilities.Effort
	info := provider.ModelInfo{
		ID:         m.ID,
		Name:       m.DisplayName,
		Deprecated: m.Lifecycle == sdk.BetaModelInfoLifecycleDeprecated,
		Effort:     effort.Supported,
	}
	if !effort.Supported {
		return info
	}
	levels := []struct {
		name string
		ok   bool
	}{
		{"low", effort.Low.Supported},
		{"medium", effort.Medium.Supported},
		{"high", effort.High.Supported},
		{"xhigh", effort.Xhigh.Supported},
		{"max", effort.Max.Supported},
	}
	for _, l := range levels {
		if l.ok {
			info.Efforts = append(info.Efforts, l.name)
		}
	}
	return info
}

func isThinking(raw json.RawMessage) bool {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return false
	}
	return head.Type == "thinking" || head.Type == "redacted_thinking"
}

func (c *Client) Complete(ctx context.Context, req provider.Request) (*provider.Response, error) {
	params, err := buildParams(req)
	if err != nil {
		return nil, err
	}
	for attempt := 1; ; attempt++ {
		resp, err := c.stream(ctx, params, req)
		if !errors.Is(err, ErrStalled) || attempt == stallAttempts || ctx.Err() != nil {
			return resp, err
		}
		// Part of the answer may already be on the screen.
		if req.OnText != nil {
			req.OnText("\n[a resposta travou; pedindo de novo]\n")
		}
	}
}

// stream makes one streamed request, given up after stall of silence.
func (c *Client) stream(ctx context.Context, params sdk.BetaMessageNewParams, req provider.Request) (*provider.Response, error) {
	stall := c.stall
	if stall <= 0 {
		stall = stallTimeout
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	watchdog := time.AfterFunc(stall, func() { cancel(ErrStalled) })
	defer watchdog.Stop()

	stream := c.api.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()

	var msg sdk.BetaMessage
	for stream.Next() {
		watchdog.Reset(stall)
		event := stream.Current()
		if err := msg.Accumulate(event); err != nil {
			return nil, fmt.Errorf("montando a resposta da anthropic: %w", err)
		}
		switch ev := event.AsAny().(type) {
		case sdk.BetaRawContentBlockDeltaEvent:
			if text, ok := ev.Delta.AsAny().(sdk.BetaTextDelta); ok && req.OnText != nil {
				req.OnText(text.Text)
			}
		case sdk.BetaRawContentBlockStopEvent:
			// The input of the search is complete only when its block ends.
			if req.OnWebSearch == nil || ev.Index < 0 || int(ev.Index) >= len(msg.Content) {
				continue
			}
			if search, ok := msg.Content[ev.Index].AsAny().(sdk.BetaServerToolUseBlock); ok && search.Name == "web_search" {
				req.OnWebSearch(json.RawMessage(search.JSON.Input.Raw()))
			}
		}
	}
	// Checked before the stream error: a cut connection may end the stream
	// without one, and a half answer must not pass as whole.
	watchdog.Stop()
	if errors.Is(context.Cause(ctx), ErrStalled) {
		return nil, fmt.Errorf("%w: %s sem mandar nada", ErrStalled, stall)
	}
	if err := stream.Err(); err != nil {
		return nil, describeError(err)
	}
	return toResponse(msg)
}

func buildParams(req provider.Request) (sdk.BetaMessageNewParams, error) {
	params := sdk.BetaMessageNewParams{
		Model:     sdk.Model(req.Model),
		MaxTokens: int64(req.MaxTokens),
		// The system block closes the fixed prefix (tools render before it); the
		// top-level marker follows the growing tail of the conversation.
		CacheControl: sdk.NewBetaCacheControlEphemeralParam(),
	}
	system := req.System
	if req.WebSearch != nil && hasSearchSandbox(req.Model) {
		// The notice follows the role text in the same block, so the cache
		// marker stays on the last system block and the prefix stays fixed.
		if system != "" {
			system += "\n\n"
		}
		system += sandboxNotice
	}
	if system != "" {
		params.System = []sdk.BetaTextBlockParam{{
			Text:         system,
			CacheControl: sdk.NewBetaCacheControlEphemeralParam(),
		}}
	}
	if req.Effort != "" {
		params.OutputConfig = sdk.BetaOutputConfigParam{Effort: sdk.BetaOutputConfigEffort(req.Effort)}
	}
	if supportsFallback(req.Model) {
		params.Fallbacks = sdk.BetaFallbacksParamOfDefault()
		params.Betas = []sdk.AnthropicBeta{sdk.AnthropicBetaServerSideFallback2026_07_01}
	}

	for _, spec := range req.Tools {
		params.Tools = append(params.Tools, sdk.BetaToolUnionParam{OfTool: toolParam(spec)})
	}
	if req.WebSearch != nil {
		params.Tools = append(params.Tools, webSearchParam(req.Model, req.WebSearch.MaxUses))
	}

	for i, m := range req.Messages {
		// After pause_turn the answer goes back as the last message, and the API
		// resumes the server tool call it left pending there.
		converted, err := messageParam(m, i == len(req.Messages)-1)
		if err != nil {
			return params, fmt.Errorf("mensagem %d do histórico: %w", i, err)
		}
		if converted != nil {
			params.Messages = append(params.Messages, *converted)
		}
	}
	return params, nil
}

// supportsFallback reports whether a refusal of this model can be re-served by
// another model on the server side.
func supportsFallback(model string) bool {
	return !strings.Contains(model, "haiku")
}

func toolParam(spec provider.ToolSpec) *sdk.BetaToolParam {
	schema := sdk.BetaToolInputSchemaParam{Properties: spec.Schema["properties"]}
	if required, ok := spec.Schema["required"].([]string); ok {
		schema.Required = required
	}
	return &sdk.BetaToolParam{
		Name:        spec.Name,
		Description: param.NewOpt(spec.Description),
		InputSchema: schema,
		// Large inputs (file contents) arrive as they are generated. The tool
		// registry validates every input before running it.
		EagerInputStreaming: param.NewOpt(true),
	}
}

// sandboxNotice tells the model what the code sandbox that comes with the
// web_search_20260209 tool is, since it is easily mistaken for the user's machine.
const sandboxNotice = "# Ambiente da pesquisa na web\n" +
	"A pesquisa na web desta API vem com um sandbox remoto de execução de código (ferramentas code_execution, bash_code_execution e text_editor_code_execution). " +
	"Esse sandbox roda fora da máquina do usuário e não enxerga os arquivos do projeto: nada feito nele muda o projeto. " +
	"Arquivo e comando do projeto, só pelas ferramentas do Mister (rodar_comando, ler_arquivo, editar_arquivo, escrever_arquivo). " +
	"Dentro do sandbox, web_search devolve um texto JSON: use json.loads antes de ler os campos."

// hasSearchSandbox reports whether webSearchParam picks the version that
// brings the remote sandbox (every model but Haiku).
func hasSearchSandbox(model string) bool {
	return !strings.Contains(model, "haiku")
}

func webSearchParam(model string, maxUses int) sdk.BetaToolUnionParam {
	uses := param.NewOpt(int64(maxUses))
	if !hasSearchSandbox(model) {
		return sdk.BetaToolUnionParam{OfWebSearchTool20250305: &sdk.BetaWebSearchTool20250305Param{MaxUses: uses}}
	}
	return sdk.BetaToolUnionParam{OfWebSearchTool20260209: &sdk.BetaWebSearchTool20260209Param{MaxUses: uses}}
}

// rawHead is the part of a native block that says what it is and what it answers.
type rawHead struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
}

func readHead(raw json.RawMessage) rawHead {
	var head rawHead
	_ = json.Unmarshal(raw, &head)
	return head
}

// unansweredServerTools lists the server_tool_use blocks of a message this
// provider wrote that have no *_tool_result in the same message. That happens
// when the API stops for the client tools before running its own; the API then
// refuses the whole history while the call stays there without its result.
func unansweredServerTools(m provider.Message) map[int]bool {
	if m.Provider != Name || m.Role != provider.RoleAssistant {
		return nil
	}
	answered := map[string]bool{}
	for _, b := range m.Blocks {
		if head := readHead(b.Raw); strings.HasSuffix(head.Type, "_tool_result") && head.ToolUseID != "" {
			answered[head.ToolUseID] = true
		}
	}
	var drop map[int]bool
	for i, b := range m.Blocks {
		if b.Type != provider.BlockOpaque {
			continue
		}
		if head := readHead(b.Raw); head.Type == "server_tool_use" && !answered[head.ID] {
			if drop == nil {
				drop = map[int]bool{}
			}
			drop[i] = true
		}
	}
	return drop
}

// messageParam converts one message of the history. keepPending keeps the
// server tool calls that have no result yet: true only for the last message.
func messageParam(m provider.Message, keepPending bool) (*sdk.BetaMessageParam, error) {
	blocks := make([]sdk.BetaContentBlockParamUnion, 0, len(m.Blocks))
	var drop map[int]bool
	if !keepPending {
		drop = unansweredServerTools(m)
	}
	for i, b := range m.Blocks {
		if drop[i] {
			continue
		}
		if len(b.Raw) > 0 && m.Provider == Name {
			var native sdk.BetaContentBlockParamUnion
			if err := json.Unmarshal(b.Raw, &native); err != nil {
				return nil, fmt.Errorf("bloco nativo ilegível: %w", err)
			}
			blocks = append(blocks, native)
			continue
		}
		switch b.Type {
		case provider.BlockText:
			if b.Text != "" {
				blocks = append(blocks, sdk.NewBetaTextBlock(b.Text))
			}
		case provider.BlockToolUse:
			blocks = append(blocks, sdk.NewBetaToolUseBlock(b.ToolUseID, json.RawMessage(b.Input), b.ToolName))
		case provider.BlockToolResult:
			blocks = append(blocks, toolResultParam(b))
		case provider.BlockOpaque:
			// Written by another provider: this one cannot read it.
		}
	}
	if len(blocks) == 0 {
		return nil, nil
	}
	if m.Role == provider.RoleAssistant {
		return &sdk.BetaMessageParam{OfAssistant: &sdk.BetaAssistantMessageParam{Content: blocks}}, nil
	}
	user := sdk.NewBetaUserMessage(blocks...)
	return &user, nil
}

// toolResultParam sends the text of a tool result and then its pictures, each
// one after its label.
func toolResultParam(b provider.Block) sdk.BetaContentBlockParamUnion {
	result := sdk.NewBetaToolResultBlock(b.ToolUseID, b.Text, b.IsError)
	for _, img := range b.Images {
		if img.Label != "" {
			result.OfToolResult.Content = append(result.OfToolResult.Content,
				sdk.BetaToolResultBlockParamContentUnion{OfText: &sdk.BetaTextBlockParam{Text: img.Label}})
		}
		result.OfToolResult.Content = append(result.OfToolResult.Content, sdk.BetaToolResultBlockParamContentUnion{
			OfImage: &sdk.BetaImageBlockParam{Source: sdk.BetaImageBlockParamSourceUnion{
				OfBase64: &sdk.BetaBase64ImageSourceParam{
					Data:      base64.StdEncoding.EncodeToString(img.Data),
					MediaType: sdk.BetaBase64ImageSourceMediaType(img.MediaType),
				},
			}},
		})
	}
	return result
}

func toResponse(msg sdk.BetaMessage) (*provider.Response, error) {
	resp := &provider.Response{
		Stop: stopReason(msg.StopReason),
		Usage: provider.Usage{
			InputTokens:      msg.Usage.InputTokens,
			OutputTokens:     msg.Usage.OutputTokens,
			CacheReadTokens:  msg.Usage.CacheReadInputTokens,
			CacheWriteTokens: msg.Usage.CacheCreationInputTokens,
		},
		Message: provider.Message{Role: provider.RoleAssistant, Provider: Name},
	}
	if resp.Stop == provider.StopRefusal {
		// A refusal can arrive after partial output; that output is not an answer.
		resp.StopDetail = strings.TrimSpace(string(msg.StopDetails.Category) + " " + msg.StopDetails.Explanation)
		return resp, nil
	}

	for _, block := range msg.Content {
		raw, err := json.Marshal(block.ToParam())
		if err != nil {
			return nil, fmt.Errorf("serializando bloco da resposta: %w", err)
		}
		switch v := block.AsAny().(type) {
		case sdk.BetaTextBlock:
			resp.Message.Blocks = append(resp.Message.Blocks, provider.Block{Type: provider.BlockText, Text: v.Text, Raw: raw})
		case sdk.BetaToolUseBlock:
			input := json.RawMessage(v.JSON.Input.Raw())
			if !json.Valid(input) {
				// Input cut mid-generation: the registry rejects the empty object
				// and the model gets a clear error to retry.
				input, raw = json.RawMessage("{}"), nil
			}
			resp.Message.Blocks = append(resp.Message.Blocks, provider.Block{
				Type:      provider.BlockToolUse,
				ToolUseID: v.ID,
				ToolName:  v.Name,
				Input:     input,
				Raw:       raw,
			})
		default:
			resp.Message.Blocks = append(resp.Message.Blocks, provider.Block{Type: provider.BlockOpaque, Raw: raw})
		}
	}
	return resp, nil
}

func stopReason(r sdk.BetaStopReason) provider.StopReason {
	switch r {
	case sdk.BetaStopReasonEndTurn, sdk.BetaStopReasonStopSequence:
		return provider.StopEndTurn
	case sdk.BetaStopReasonToolUse:
		return provider.StopToolUse
	case sdk.BetaStopReasonMaxTokens:
		return provider.StopMaxTokens
	case sdk.BetaStopReasonPauseTurn:
		return provider.StopPause
	case sdk.BetaStopReasonRefusal:
		return provider.StopRefusal
	default:
		return provider.StopOther
	}
}

// apiError shows what the API said in one line and keeps the SDK error
// underneath.
type apiError struct {
	text string
	err  error
}

func (e *apiError) Error() string { return e.text }
func (e *apiError) Unwrap() error { return e.err }

func describeError(err error) error {
	var apiErr *sdk.Error
	if !errors.As(err, &apiErr) {
		return fmt.Errorf("chamando a anthropic: %w", err)
	}
	// Without a message in the body, the SDK error is all there is to show.
	detail := apiErr.Message
	if detail == "" {
		detail = err.Error()
	} else if apiErr.RequestID != "" {
		detail += " (pedido " + apiErr.RequestID + ")"
	}
	var text string
	switch apiErr.StatusCode {
	case 401, 403:
		text = fmt.Sprintf("a anthropic recusou a chave (HTTP %d): confira %s: %s", apiErr.StatusCode, APIKeyEnv, detail)
	case 429:
		text = "limite de uso da anthropic atingido (HTTP 429): " + detail
	default:
		text = fmt.Sprintf("a anthropic devolveu HTTP %d: %s", apiErr.StatusCode, detail)
	}
	return &apiError{text: text, err: err}
}
