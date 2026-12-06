package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/MatheusGustav/mister/internal/provider"
)

type recorded struct {
	body map[string]any
	beta string
	key  string
}

// fakeAPI answers every request with the given SSE stream and keeps the
// requests it received.
type fakeAPI struct {
	mu       sync.Mutex
	requests []recorded
	stream   string
	status   int
}

func (f *fakeAPI) client(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(data, &body)
		f.mu.Lock()
		f.requests = append(f.requests, recorded{body: body, beta: r.Header.Get("anthropic-beta"), key: r.Header.Get("x-api-key") + r.Header.Get("Authorization")})
		f.mu.Unlock()
		if f.status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Request-Id", "req_teste")
			w.WriteHeader(f.status)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, f.stream)
	}))
	t.Cleanup(srv.Close)
	return NewWithOptions(option.WithBaseURL(srv.URL), option.WithAPIKey("chave-de-teste"), option.WithMaxRetries(0))
}

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		var probe struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(e), &probe)
		b.WriteString("event: " + probe.Type + "\ndata: " + e + "\n\n")
	}
	return b.String()
}

const messageStart = `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":20,"output_tokens":1}}}`

func toolUseStream() string {
	return sse(
		messageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"vou ler o arquivo"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"assinatura-123"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Vou "}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"ler."}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"ler_arquivo","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"caminho\":"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"a.txt\"}"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":15}}`,
		`{"type":"message_stop"}`,
	)
}

func schema(required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{"caminho": map[string]any{"type": "string"}}, "required": required}
}

func baseRequest() provider.Request {
	return provider.Request{
		Model:     "claude-opus-5-5",
		Effort:    "high",
		MaxTokens: 4000,
		System:    "instruções do agente",
		Tools: []provider.ToolSpec{
			{Name: "editar_arquivo", Description: "edita", Schema: schema("caminho")},
			{Name: "ler_arquivo", Description: "lê", Schema: schema("caminho")},
		},
		WebSearch: &provider.WebSearch{MaxUses: 4},
		Messages:  []provider.Message{provider.UserText("leia a.txt")},
	}
}

func TestClient_Complete_RequestShape(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	if _, err := api.client(t).Complete(context.Background(), baseRequest()); err != nil {
		t.Fatal(err)
	}
	req := api.requests[0]
	body := req.body

	if !strings.Contains(req.key, "chave-de-teste") {
		t.Errorf("a chave não foi no cabeçalho: %q", req.key)
	}
	if body["model"] != "claude-opus-5-5" || body["max_tokens"] != float64(4000) || body["stream"] != true {
		t.Errorf("modelo, limite ou streaming inesperados: %v %v %v", body["model"], body["max_tokens"], body["stream"])
	}
	if effort := body["output_config"].(map[string]any)["effort"]; effort != "high" {
		t.Errorf("effort = %v", effort)
	}
	if _, has := body["thinking"]; has {
		t.Error("thinking não deve ser enviado: os modelos atuais já pensam por conta própria")
	}

	system := body["system"].([]any)[0].(map[string]any)
	// With the 20260209 search the sandbox notice follows the role text (see TestBuildParams_SandboxNotice).
	if text, _ := system["text"].(string); !strings.HasPrefix(text, "instruções do agente") || system["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Errorf("o bloco de instruções deveria fechar o começo fixo com um ponto de cache: %v", system)
	}
	if top := body["cache_control"].(map[string]any); top["type"] != "ephemeral" {
		t.Errorf("faltou o ponto de cache automático da conversa: %v", top)
	}

	tools := body["tools"].([]any)
	var names []string
	for _, raw := range tools {
		names = append(names, raw.(map[string]any)["name"].(string))
	}
	if got := strings.Join(names, ","); got != "editar_arquivo,ler_arquivo,web_search" {
		t.Errorf("ferramentas = %s; quero as do cliente na ordem recebida e a pesquisa nativa por último", got)
	}
	first := tools[0].(map[string]any)
	if first["eager_input_streaming"] != true || first["description"] != "edita" {
		t.Errorf("definição da ferramenta inesperada: %v", first)
	}
	inputSchema := first["input_schema"].(map[string]any)
	if inputSchema["type"] != "object" || inputSchema["required"].([]any)[0] != "caminho" || inputSchema["properties"].(map[string]any)["caminho"] == nil {
		t.Errorf("schema da ferramenta inesperado: %v", inputSchema)
	}
	search := tools[2].(map[string]any)
	if search["type"] != "web_search_20260209" || search["max_uses"] != float64(4) {
		t.Errorf("pesquisa nativa inesperada: %v", search)
	}

	if body["fallbacks"] != "default" || !strings.Contains(req.beta, "server-side-fallback-2026-07-01") {
		t.Errorf("faltou o fallback de recusa: fallbacks=%v beta=%q", body["fallbacks"], req.beta)
	}
}

func TestClient_Complete_ParsesResponse(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	var streamed strings.Builder
	req := baseRequest()
	req.OnText = func(delta string) { streamed.WriteString(delta) }
	resp, err := api.client(t).Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}

	if resp.Stop != provider.StopToolUse {
		t.Errorf("Stop = %q, quero tool_use", resp.Stop)
	}
	if streamed.String() != "Vou ler." || resp.Message.Text() != "Vou ler." {
		t.Errorf("texto transmitido %q, texto final %q", streamed.String(), resp.Message.Text())
	}
	want := provider.Usage{InputTokens: 10, OutputTokens: 15, CacheReadTokens: 20, CacheWriteTokens: 5}
	if resp.Usage != want {
		t.Errorf("Usage = %+v, quero %+v", resp.Usage, want)
	}
	if resp.Usage.ContextTokens() != 35 {
		t.Errorf("ContextTokens = %d, quero 35", resp.Usage.ContextTokens())
	}
	if resp.Message.Provider != Name || len(resp.Message.Blocks) != 3 {
		t.Fatalf("mensagem inesperada: %+v", resp.Message)
	}
	if resp.Message.Blocks[0].Type != provider.BlockOpaque {
		t.Errorf("o raciocínio deveria ser um bloco opaco: %+v", resp.Message.Blocks[0])
	}
	uses := resp.Message.ToolUses()
	if len(uses) != 1 || uses[0].ToolUseID != "toolu_1" || uses[0].ToolName != "ler_arquivo" {
		t.Fatalf("chamada de ferramenta inesperada: %+v", uses)
	}
	var input map[string]string
	if err := json.Unmarshal(uses[0].Input, &input); err != nil || input["caminho"] != "a.txt" {
		t.Errorf("entrada da ferramenta = %s (%v)", uses[0].Input, err)
	}
}

// The assistant message must go back exactly as it came, thinking signature
// included, even after being saved to disk and loaded again.
func TestClient_Complete_ReplaysAssistantMessage(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	client := api.client(t)
	first, err := client.Complete(context.Background(), baseRequest())
	if err != nil {
		t.Fatal(err)
	}

	saved, err := json.Marshal(first.Message)
	if err != nil {
		t.Fatal(err)
	}
	var loaded provider.Message
	if err := json.Unmarshal(saved, &loaded); err != nil {
		t.Fatal(err)
	}
	req := baseRequest()
	req.Messages = append(req.Messages, loaded, provider.Message{Role: provider.RoleUser, Blocks: []provider.Block{
		provider.ToolResult("toolu_1", "conteúdo de a.txt", false),
		{Type: provider.BlockText, Text: "[aviso] algo"},
	}})
	if _, err := client.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	messages := api.requests[1].body["messages"].([]any)
	if len(messages) != 3 {
		t.Fatalf("quero 3 mensagens, veio %d", len(messages))
	}
	assistant := messages[1].(map[string]any)
	content := assistant["content"].([]any)
	if assistant["role"] != "assistant" || len(content) != 3 {
		t.Fatalf("mensagem do assistente inesperada: %v", assistant)
	}
	thinking := content[0].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "vou ler o arquivo" || thinking["signature"] != "assinatura-123" {
		t.Errorf("o raciocínio não voltou igual: %v", thinking)
	}
	toolUse := content[2].(map[string]any)
	if toolUse["type"] != "tool_use" || toolUse["id"] != "toolu_1" || toolUse["input"].(map[string]any)["caminho"] != "a.txt" {
		t.Errorf("a chamada de ferramenta não voltou igual: %v", toolUse)
	}
	results := messages[2].(map[string]any)["content"].([]any)
	result := results[0].(map[string]any)
	if result["type"] != "tool_result" || result["tool_use_id"] != "toolu_1" {
		t.Errorf("resultado da ferramenta inesperado: %v", result)
	}
	if results[1].(map[string]any)["text"] != "[aviso] algo" {
		t.Errorf("o texto depois do resultado se perdeu: %v", results[1])
	}
}

func TestClient_Complete_ReportsNativeWebSearch(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: sse(
		messageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"go 1.27\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Achei."}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	)}
	var searches []string
	req := baseRequest()
	req.OnWebSearch = func(input json.RawMessage) { searches = append(searches, string(input)) }
	if _, err := api.client(t).Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(searches) != 1 || searches[0] != `{"query":"go 1.27"}` {
		t.Errorf("pesquisas avisadas = %q, quero a pesquisa com a entrada completa", searches)
	}
}

func TestClient_DropReasoning(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	client := api.client(t)
	resp, err := client.Complete(context.Background(), baseRequest())
	if err != nil {
		t.Fatal(err)
	}

	clean := client.DropReasoning(resp.Message)
	if len(clean.Blocks) != 2 || clean.Text() != "Vou ler." || len(clean.ToolUses()) != 1 {
		t.Errorf("só o raciocínio deveria sair: %+v", clean.Blocks)
	}
	if len(resp.Message.Blocks) != 3 {
		t.Error("a mensagem original não pode mudar")
	}

	search := provider.Message{Role: provider.RoleAssistant, Provider: Name, Blocks: []provider.Block{
		{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"redacted_thinking","data":"x"}`)},
		{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"server_tool_use","id":"s1","name":"web_search","input":{}}`)},
	}}
	if clean := client.DropReasoning(search); len(clean.Blocks) != 1 || !strings.Contains(string(clean.Blocks[0].Raw), "server_tool_use") {
		t.Errorf("a pesquisa do provedor deveria ficar: %+v", clean.Blocks)
	}

	other := provider.Message{Role: provider.RoleAssistant, Provider: "outro", Blocks: []provider.Block{
		{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"thinking"}`)},
	}}
	if clean := client.DropReasoning(other); len(clean.Blocks) != 1 {
		t.Error("mensagem de outro provedor não é mexida")
	}
}

func TestClient_Complete_MessagesFromAnotherProvider(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	req := baseRequest()
	req.Messages = append(req.Messages, provider.Message{Role: provider.RoleAssistant, Provider: "outro", Blocks: []provider.Block{
		{Type: provider.BlockOpaque, Raw: json.RawMessage(`{"type":"coisa_do_outro"}`)},
		{Type: provider.BlockText, Text: "texto do outro", Raw: json.RawMessage(`{"formato":"do outro"}`)},
		{Type: provider.BlockToolUse, ToolUseID: "x1", ToolName: "ler_arquivo", Input: json.RawMessage(`{"caminho":"b"}`)},
	}}, provider.Message{Role: provider.RoleUser, Blocks: []provider.Block{provider.ToolResult("x1", "falhou", true)}})
	if _, err := api.client(t).Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	messages := api.requests[0].body["messages"].([]any)
	content := messages[1].(map[string]any)["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("o bloco opaco de outro provedor deveria ficar de fora: %v", content)
	}
	if content[0].(map[string]any)["text"] != "texto do outro" || content[1].(map[string]any)["name"] != "ler_arquivo" {
		t.Errorf("texto e chamada deveriam ser remontados dos campos neutros: %v", content)
	}
	if result := messages[2].(map[string]any)["content"].([]any)[0].(map[string]any); result["is_error"] != true {
		t.Errorf("o erro da ferramenta deveria ir marcado: %v", result)
	}
}

func opaque(raw string) provider.Block {
	return provider.Block{Type: provider.BlockOpaque, Raw: json.RawMessage(raw)}
}

func toolUse(id string) provider.Block {
	return provider.Block{
		Type: provider.BlockToolUse, ToolUseID: id, ToolName: "editar_arquivo", Input: json.RawMessage(`{"caminho":"a"}`),
		Raw: json.RawMessage(`{"type":"tool_use","id":"` + id + `","name":"editar_arquivo","input":{"caminho":"a"}}`),
	}
}

// sentMessages sends the history and returns the messages that went to the API.
func sentMessages(t *testing.T, history ...provider.Message) []any {
	t.Helper()
	api := &fakeAPI{stream: toolUseStream()}
	req := baseRequest()
	req.Messages = append(req.Messages, history...)
	if _, err := api.client(t).Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	return api.requests[0].body["messages"].([]any)
}

func contentTypes(message any) []string {
	var types []string
	for _, b := range message.(map[string]any)["content"].([]any) {
		block := b.(map[string]any)
		types = append(types, block["type"].(string)+":"+firstString(block, "id", "tool_use_id"))
	}
	return types
}

func firstString(block map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := block[k].(string); ok {
			return s
		}
	}
	return ""
}

// The shape of the history that broke a session: the API stopped for the
// client tools with a sandbox call still pending, and refused every request
// after it while that call had no result.
func TestClient_Complete_DropsUnansweredServerToolUse(t *testing.T) {
	t.Parallel()
	messages := sentMessages(t,
		provider.Message{Role: provider.RoleAssistant, Provider: Name, Blocks: []provider.Block{
			opaque(`{"type":"thinking","thinking":"vou editar","signature":"sig"}`),
			toolUse("toolu_a"),
			toolUse("toolu_b"),
			toolUse("toolu_c"),
			opaque(`{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution","input":{"command":"ls"}}`),
		}},
		provider.Message{Role: provider.RoleUser, Blocks: []provider.Block{
			provider.ToolResult("toolu_a", "ok", false),
			provider.ToolResult("toolu_b", "ok", false),
			provider.ToolResult("toolu_c", "ok", false),
		}},
	)
	if len(messages) != 3 {
		t.Fatalf("quero 3 mensagens, vieram %d", len(messages))
	}
	got := strings.Join(contentTypes(messages[1]), ",")
	if want := "thinking:,tool_use:toolu_a,tool_use:toolu_b,tool_use:toolu_c"; got != want {
		t.Errorf("assistente enviado = %s\nquero %s", got, want)
	}
}

func TestClient_Complete_KeepsAnsweredServerToolUse(t *testing.T) {
	t.Parallel()
	messages := sentMessages(t,
		provider.Message{Role: provider.RoleAssistant, Provider: Name, Blocks: []provider.Block{
			opaque(`{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"go"}}`),
			opaque(`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[]}`),
			opaque(`{"type":"server_tool_use","id":"srvtoolu_2","name":"bash_code_execution","input":{"command":"ls"}}`),
			opaque(`{"type":"bash_code_execution_tool_result","tool_use_id":"srvtoolu_2","content":{"type":"bash_code_execution_result","stdout":"","stderr":"","return_code":0,"content":[]}}`),
			opaque(`{"type":"server_tool_use","id":"srvtoolu_3","name":"bash_code_execution","input":{"command":"pwd"}}`),
			{Type: provider.BlockText, Text: "Achei.", Raw: json.RawMessage(`{"type":"text","text":"Achei."}`)},
		}},
		provider.UserText("e agora?"),
	)
	got := strings.Join(contentTypes(messages[1]), ",")
	want := "server_tool_use:srvtoolu_1,web_search_tool_result:srvtoolu_1," +
		"server_tool_use:srvtoolu_2,bash_code_execution_tool_result:srvtoolu_2,text:"
	if got != want {
		t.Errorf("assistente enviado = %s\nquero %s", got, want)
	}
}

// After pause_turn the answer goes back as the last message and the API
// resumes the server tool call left pending in it.
func TestClient_Complete_PausedAnswerKeepsPendingServerToolUse(t *testing.T) {
	t.Parallel()
	messages := sentMessages(t,
		provider.Message{Role: provider.RoleAssistant, Provider: Name, Blocks: []provider.Block{
			opaque(`{"type":"thinking","thinking":"vou rodar","signature":"sig"}`),
			opaque(`{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution","input":{"command":"ls"}}`),
		}},
	)
	if len(messages) != 2 {
		t.Fatalf("quero 2 mensagens, vieram %d", len(messages))
	}
	got := strings.Join(contentTypes(messages[1]), ",")
	if want := "thinking:,server_tool_use:srvtoolu_1"; got != want {
		t.Errorf("assistente enviado = %s\nquero %s", got, want)
	}
}

func TestClient_Complete_OnlyUnansweredServerToolUseSendsNoMessage(t *testing.T) {
	t.Parallel()
	messages := sentMessages(t,
		provider.Message{Role: provider.RoleAssistant, Provider: Name, Blocks: []provider.Block{
			opaque(`{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution","input":{"command":"ls"}}`),
		}},
		provider.UserText("continue"),
	)
	for i, m := range messages {
		if content := m.(map[string]any)["content"].([]any); len(content) == 0 {
			t.Errorf("mensagem %d foi vazia", i)
		}
		if m.(map[string]any)["role"] == "assistant" {
			t.Errorf("a mensagem do assistente sem nada a enviar deveria ficar de fora: %v", m)
		}
	}
	if len(messages) != 2 {
		t.Errorf("quero as 2 mensagens do usuário, vieram %d", len(messages))
	}
}

func TestClient_Complete_ModelVariations(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	req := baseRequest()
	req.Model = "claude-haiku-5-5"
	req.Effort = ""
	req.System = ""
	if _, err := api.client(t).Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	body := api.requests[0].body
	if _, has := body["fallbacks"]; has {
		t.Error("o haiku não tem fallback de recusa no servidor")
	}
	if _, has := body["output_config"]; has {
		t.Error("sem esforço definido o campo não deve ir")
	}
	if _, has := body["system"]; has {
		t.Error("instruções vazias não viram bloco")
	}
	tools := body["tools"].([]any)
	if search := tools[len(tools)-1].(map[string]any); search["type"] != "web_search_20250305" {
		t.Errorf("o haiku usa a versão básica da pesquisa: %v", search["type"])
	}
}

func TestBuildParams_SandboxNotice(t *testing.T) {
	t.Parallel()
	systemOf := func(model, system string, search bool) []sdk.BetaTextBlockParam {
		req := baseRequest()
		req.Model, req.System = model, system
		if !search {
			req.WebSearch = nil
		}
		params, err := buildParams(req)
		if err != nil {
			t.Fatal(err)
		}
		return params.System
	}

	got := systemOf("claude-opus-5-5", "instruções do agente", true)
	if len(got) == 0 {
		t.Fatal("system vazio")
	}
	last := got[len(got)-1]
	if !strings.HasPrefix(got[0].Text, "instruções do agente\n\n") || !strings.HasSuffix(last.Text, sandboxNotice) {
		t.Errorf("o system deveria ter o papel e terminar com o aviso: %q", last.Text)
	}
	if last.CacheControl.Type == "" {
		t.Error("o ponto de cache deveria estar no último bloco do system")
	}
	for _, b := range got[:len(got)-1] {
		if b.CacheControl.Type != "" {
			t.Error("só o último bloco do system leva o ponto de cache")
		}
	}

	if only := systemOf("claude-opus-5-5", "", true); len(only) != 1 || only[0].Text != sandboxNotice {
		t.Errorf("sem papel, o system deveria ser só o aviso: %v", only)
	}
	for name, got := range map[string][]sdk.BetaTextBlockParam{
		"haiku":          systemOf("claude-haiku-5-5", "instruções do agente", true),
		"sem pesquisa":   systemOf("claude-opus-5-5", "instruções do agente", false),
		"haiku sem pesq": systemOf("claude-haiku-5-5", "instruções do agente", false),
	} {
		if len(got) != 1 || got[0].Text != "instruções do agente" || got[0].CacheControl.Type == "" {
			t.Errorf("%s: o system deveria ficar idêntico ao de antes: %v", name, got)
		}
	}
	if none := systemOf("claude-haiku-5-5", "", true); len(none) != 0 {
		t.Errorf("haiku sem papel não gera system: %v", none)
	}
}

func TestClient_Complete_Refusal(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: sse(
		messageStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"resposta pela metade"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_sequence":null,"stop_details":{"type":"refusal","category":"cyber","explanation":"motivo"}},"usage":{"output_tokens":3}}`,
		`{"type":"message_stop"}`,
	)}
	resp, err := api.client(t).Complete(context.Background(), baseRequest())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Stop != provider.StopRefusal {
		t.Fatalf("Stop = %q, quero refusal", resp.Stop)
	}
	if len(resp.Message.Blocks) != 0 {
		t.Errorf("a saída parcial de uma recusa não é resposta: %+v", resp.Message.Blocks)
	}
}

func TestClient_Complete_APIError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, "a anthropic recusou a chave (HTTP 401): confira " + APIKeyEnv + ": invalid x-api-key (pedido req_teste)"},
		{http.StatusTooManyRequests, "limite de uso da anthropic atingido (HTTP 429): invalid x-api-key (pedido req_teste)"},
		{http.StatusBadRequest, "a anthropic devolveu HTTP 400: invalid x-api-key (pedido req_teste)"},
	}
	for _, tt := range tests {
		api := &fakeAPI{status: tt.status}
		_, err := api.client(t).Complete(context.Background(), baseRequest())
		if err == nil || err.Error() != tt.want {
			t.Errorf("HTTP %d: erro = %v\nquero %s", tt.status, err, tt.want)
		}
		var apiErr *sdk.Error
		if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.status {
			t.Errorf("HTTP %d: o erro do SDK deveria continuar por baixo: %v", tt.status, err)
		}
	}
}

func TestNew_RequiresAPIKey(t *testing.T) {
	t.Setenv(APIKeyEnv, "")
	if _, err := New(); !errors.Is(err, ErrNoAPIKey) {
		t.Errorf("sem a variável, erro = %v; quero ErrNoAPIKey", err)
	}
	t.Setenv(APIKeyEnv, "qualquer")
	if client, err := New(); err != nil || client == nil || !client.Capabilities().NativeWebSearch {
		t.Errorf("com a variável deveria criar o cliente: %v", err)
	}
}

func TestClient_Complete_ToolResultWithImages(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{stream: toolUseStream()}
	client := api.client(t)
	first, err := client.Complete(context.Background(), baseRequest())
	if err != nil {
		t.Fatal(err)
	}
	result := provider.ToolResult("toolu_1", "dois prints", false)
	result.Images = []provider.Image{
		{Label: "desktop 1440x900", MediaType: "image/png", Data: []byte("png-falso")},
		{MediaType: "image/jpeg", Data: []byte("jpeg-falso")},
	}
	req := baseRequest()
	req.Messages = append(req.Messages, first.Message, provider.Message{Role: provider.RoleUser, Blocks: []provider.Block{result}})
	if _, err := client.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	messages := api.requests[1].body["messages"].([]any)
	sent := messages[len(messages)-1].(map[string]any)["content"].([]any)[0].(map[string]any)
	content := sent["content"].([]any)
	if len(content) != 4 {
		t.Fatalf("quero texto, rótulo, imagem e imagem; vieram %d blocos: %v", len(content), content)
	}
	if content[0].(map[string]any)["text"] != "dois prints" || content[1].(map[string]any)["text"] != "desktop 1440x900" {
		t.Errorf("o texto e o rótulo não vieram antes da imagem: %v", content[:2])
	}
	for i, want := range []struct{ media, data string }{{"image/png", "png-falso"}, {"image/jpeg", "jpeg-falso"}} {
		block := content[2+i].(map[string]any)
		source, _ := block["source"].(map[string]any)
		if block["type"] != "image" || source["type"] != "base64" || source["media_type"] != want.media ||
			source["data"] != base64.StdEncoding.EncodeToString([]byte(want.data)) {
			t.Errorf("imagem %d inesperada: %v", i, block)
		}
	}
}

// hangingAPI starts an answer and then goes quiet, without closing, for the
// first hangs requests; the ones after get the whole stream.
func hangingAPI(t *testing.T, hangs int, stream string) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if int(calls.Add(1)) <= hangs {
			_, _ = io.WriteString(w, sse(messageStart))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, stream)
	}))
	t.Cleanup(srv.Close)
	c := NewWithOptions(option.WithBaseURL(srv.URL), option.WithAPIKey("chave-de-teste"), option.WithMaxRetries(0))
	c.stall = 50 * time.Millisecond
	return c, &calls
}

func TestClient_Complete_HungAnswerIsAskedAgain(t *testing.T) {
	t.Parallel()
	client, calls := hangingAPI(t, 1, toolUseStream())
	var streamed strings.Builder
	req := baseRequest()
	req.OnText = func(delta string) { streamed.WriteString(delta) }

	resp, err := client.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("a segunda tentativa devia dar certo: %v", err)
	}
	if calls.Load() != 2 {
		t.Errorf("pedidos = %d, quero 2", calls.Load())
	}
	if resp.Message.Text() != "Vou ler." {
		t.Errorf("resposta = %q", resp.Message.Text())
	}
	if !strings.Contains(streamed.String(), "a resposta travou") {
		t.Errorf("a tela não avisou da nova tentativa: %q", streamed.String())
	}
}

func TestClient_Complete_GivesUpOnAnAnswerThatKeepsHanging(t *testing.T) {
	t.Parallel()
	client, calls := hangingAPI(t, 99, toolUseStream())

	_, err := client.Complete(context.Background(), baseRequest())
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("erro = %v, quero ErrStalled", err)
	}
	if calls.Load() != stallAttempts {
		t.Errorf("pedidos = %d, quero %d", calls.Load(), stallAttempts)
	}
}

func TestClient_Complete_CancelIsNotAStall(t *testing.T) {
	t.Parallel()
	client, calls := hangingAPI(t, 99, toolUseStream())
	client.stall = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := client.Complete(ctx, baseRequest())
	if err == nil || errors.Is(err, ErrStalled) {
		t.Fatalf("cancelar devia dar erro de cancelamento, não de travamento: %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("cancelado não deve pedir de novo: %d pedidos", calls.Load())
	}
}

// modelJSON is one model of the listing, as the API sends it.
func modelJSON(id, name, lifecycle string, effort map[string]bool) string {
	levels := `"supported":false`
	if effort != nil {
		levels = `"supported":true`
		for _, l := range []string{"low", "medium", "high", "xhigh", "max"} {
			levels += fmt.Sprintf(`,%q:{"supported":%t}`, l, effort[l])
		}
	}
	return fmt.Sprintf(`{"id":%q,"display_name":%q,"lifecycle":%q,"type":"model","created_at":"2026-01-01T00:00:00Z","capabilities":{"effort":{%s}}}`,
		id, name, lifecycle, levels)
}

func TestClient_ListModels(t *testing.T) {
	t.Parallel()
	var (
		mu     sync.Mutex
		cursor []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.Error(w, "inesperado: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		after := r.URL.Query().Get("after_id")
		mu.Lock()
		cursor = append(cursor, after)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch after {
		case "":
			_, _ = fmt.Fprintf(w, `{"data":[%s,%s],"has_more":true,"first_id":"novo","last_id":"velho"}`,
				modelJSON("novo", "Novo 5", "active", map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}),
				modelJSON("velho", "Velho 4", "deprecated", map[string]bool{"low": true, "high": true}))
		case "velho":
			_, _ = fmt.Fprintf(w, `{"data":[%s,%s],"has_more":false,"first_id":"aposentado","last_id":"sem-esforco"}`,
				modelJSON("aposentado", "Aposentado 3", "retired", map[string]bool{"low": true}),
				modelJSON("sem-esforco", "Sem Esforço", "active", nil))
		default:
			http.Error(w, "cursor inesperado "+after, http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	client := NewWithOptions(option.WithBaseURL(srv.URL), option.WithAPIKey("chave-de-teste"), option.WithMaxRetries(0))

	var lister provider.ModelLister = client
	got, err := lister.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []provider.ModelInfo{
		{ID: "novo", Name: "Novo 5", Effort: true, Efforts: []string{"low", "medium", "high", "xhigh", "max"}},
		{ID: "velho", Name: "Velho 4", Deprecated: true, Effort: true, Efforts: []string{"low", "high"}},
		{ID: "sem-esforco", Name: "Sem Esforço"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("modelos =\n%+v\nquero\n%+v", got, want)
	}
	if fmt.Sprint(cursor) != fmt.Sprint([]string{"", "velho"}) {
		t.Errorf("as páginas deveriam vir em ordem pelo cursor: %q", cursor)
	}
	if got[1].AcceptsEffort("medium") || !got[1].AcceptsEffort("high") || !got[2].AcceptsEffort("") || got[2].AcceptsEffort("low") {
		t.Errorf("AcceptsEffort não bate com os níveis: %+v", got)
	}
}

func TestClient_ListModels_APIError(t *testing.T) {
	t.Parallel()
	api := &fakeAPI{status: http.StatusUnauthorized}
	_, err := api.client(t).ListModels(context.Background())
	want := "a anthropic recusou a chave (HTTP 401): confira " + APIKeyEnv + ": invalid x-api-key (pedido req_teste)"
	if err == nil || err.Error() != want {
		t.Errorf("erro = %v\nquero %s", err, want)
	}
}
