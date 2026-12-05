package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/MatheusGustav/mister/internal/provider"
	"github.com/MatheusGustav/mister/internal/tool"
)

// printTool returns parts pictures of source, as the screenshot tool does.
func printTool(name, source string, parts int) tool.Tool {
	return simpleTool(name, false, func(context.Context) tool.Result {
		res := tool.OK("print de %s", source)
		for i := range parts {
			res.Images = append(res.Images, provider.Image{
				Label: fmt.Sprintf("%s parte %d", source, i+1), MediaType: "image/png", Data: make([]byte, 64<<10), Source: source,
			})
		}
		return res
	})
}

// calls makes the model call the given tools, one per answer, and then stop.
func calls(names ...string) func(int, provider.Request) (*provider.Response, error) {
	return func(n int, _ provider.Request) (*provider.Response, error) {
		if n < len(names) {
			return use(toolUse{id: fmt.Sprintf("t%d", n), name: names[n], input: map[string]any{}}), nil
		}
		return say("fim"), nil
	}
}

// imageGroups lists, in order, the tool results that still hold pictures,
// by tool use id, with how many each holds.
func imageGroups(history []provider.Message) []string {
	var out []string
	for _, m := range history {
		for _, b := range m.Blocks {
			if len(b.Images) > 0 {
				out = append(out, fmt.Sprintf("%s:%d", b.ToolUseID, len(b.Images)))
			}
		}
	}
	return out
}

func resultOf(history []provider.Message, id string) provider.Block {
	for _, m := range history {
		for _, b := range m.Blocks {
			if b.Type == provider.BlockToolResult && b.ToolUseID == id {
				return b
			}
		}
	}
	return provider.Block{}
}

func TestImages_NewerPrintOfTheSamePageReplacesTheOlder(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{}, calls("painel", "login", "painel"),
		printTool("painel", "localhost/painel desktop", 1), printTool("login", "localhost/login desktop", 1))

	if _, err := h.agent.Run(context.Background(), "confira"); err != nil {
		t.Fatal(err)
	}
	history := h.agent.snapshot()
	if got := strings.Join(imageGroups(history), " "); got != "t1:1 t2:1" {
		t.Errorf("prints que sobraram = %s, quero o do login e o painel mais novo", got)
	}
	if old := resultOf(history, "t0"); !strings.Contains(old.Text, "substituído por um print mais novo") {
		t.Errorf("o print antigo não deixou nota: %q", old.Text)
	}
	// The request after the replacement already goes without it.
	last := h.provider.request(h.provider.count() - 1)
	if got := strings.Join(imageGroups(last.Messages), " "); got != "t1:1 t2:1" {
		t.Errorf("o modelo ainda recebeu o print antigo: %s", got)
	}
	if len(h.journal.resets) != 1 {
		t.Errorf("o diário devia ser regravado uma vez, foi %d", len(h.journal.resets))
	}
}

func TestImages_PastTheLimitOnlyTheNewestStay(t *testing.T) {
	t.Parallel()
	names := make([]string, imagesMax+1)
	tools := make([]tool.Tool, imagesMax+1)
	for i := range names {
		names[i] = fmt.Sprintf("p%d", i)
		tools[i] = printTool(names[i], fmt.Sprintf("pagina-%d", i), 1)
	}
	h := newHarness(t, Settings{}, calls(names...), tools...)

	if _, err := h.agent.Run(context.Background(), "confira"); err != nil {
		t.Fatal(err)
	}
	history := h.agent.snapshot()
	want := fmt.Sprintf("t%d:1 t%d:1", imagesMax-1, imagesMax)
	if got := strings.Join(imageGroups(history), " "); got != want {
		t.Errorf("prints que sobraram = %s, quero %s", got, want)
	}
	if !strings.Contains(resultOf(history, "t0").Text, "removido para liberar memória") {
		t.Errorf("o print cortado não deixou nota: %q", resultOf(history, "t0").Text)
	}
	// The six first pictures stayed together until the seventh: one cut.
	if len(h.journal.resets) != 1 {
		t.Errorf("o corte devia ser de uma vez só, foram %d", len(h.journal.resets))
	}
}

func TestImages_AWholePageCountsAsOne(t *testing.T) {
	t.Parallel()
	names := []string{"inteira"}
	tools := []tool.Tool{printTool("inteira", "localhost/longa desktop", 6)}
	for i := range imagesMax - 1 {
		names = append(names, fmt.Sprintf("p%d", i))
		tools = append(tools, printTool(names[i+1], fmt.Sprintf("pagina-%d", i), 1))
	}
	h := newHarness(t, Settings{}, calls(names...), tools...)

	if _, err := h.agent.Run(context.Background(), "confira"); err != nil {
		t.Fatal(err)
	}
	groups := imageGroups(h.agent.snapshot())
	if len(groups) != imagesMax || groups[0] != "t0:6" {
		t.Errorf("a página inteira em 6 partes devia contar como um grupo e ficar: %v", groups)
	}
}

func TestImages_DropImagesClearsTheConversation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Settings{}, calls("painel"), printTool("painel", "localhost/painel desktop", 2))
	if _, err := h.agent.Run(context.Background(), "confira"); err != nil {
		t.Fatal(err)
	}
	before := h.agent.Stats().HistoryBytes

	if err := h.agent.DropImages(); err != nil {
		t.Fatal(err)
	}
	history := h.agent.snapshot()
	if groups := imageGroups(history); len(groups) != 0 {
		t.Errorf("sobraram prints: %v", groups)
	}
	if !strings.Contains(resultOf(history, "t0").Text, "removido ao fim da rodada") {
		t.Errorf("sem nota do que saiu: %q", resultOf(history, "t0").Text)
	}
	stats := h.agent.Stats()
	if stats.HistoryBytes >= before || stats.PeakHistoryBytes < before {
		t.Errorf("a memória não caiu ou o pico se perdeu: antes %d, agora %d, pico %d", before, stats.HistoryBytes, stats.PeakHistoryBytes)
	}
	if n := len(h.journal.resets); n == 0 || len(imageGroups(h.journal.resets[n-1])) != 0 {
		t.Error("o diário não foi regravado sem os prints")
	}
	// Nothing left to drop: the journal is not rewritten again.
	resets := len(h.journal.resets)
	if err := h.agent.DropImages(); err != nil || len(h.journal.resets) != resets {
		t.Errorf("sem prints, DropImages não devia regravar (err %v)", err)
	}
}

func TestImages_RestoreTrimsAnOldHistory(t *testing.T) {
	t.Parallel()
	var history []provider.Message
	for i := range imagesMax + 2 {
		id := fmt.Sprintf("t%d", i)
		history = append(history,
			use(toolUse{id: id, name: "p", input: map[string]any{}}).Message,
			provider.Message{Role: provider.RoleUser, Blocks: []provider.Block{{
				Type: provider.BlockToolResult, ToolUseID: id, Text: "print",
				Images: []provider.Image{{Label: "x", MediaType: "image/png", Data: []byte("img"), Source: fmt.Sprintf("pagina-%d", i)}},
			}}})
	}
	h := newHarness(t, Settings{}, calls())
	if err := h.agent.Restore(history, nil); err != nil {
		t.Fatal(err)
	}
	if got := len(imageGroups(h.agent.snapshot())); got != imagesKept {
		t.Errorf("depois de restaurar sobraram %d grupos de prints, quero %d", got, imagesKept)
	}
	if len(imageGroups(history)) != imagesMax+2 {
		t.Error("o histórico recebido foi alterado no lugar")
	}
	if len(h.journal.resets) != 1 {
		t.Errorf("o diário devia ser regravado uma vez, foi %d", len(h.journal.resets))
	}
}

func TestRuntime_FinishedThreadDropsItsPrints(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		seen []string
	)
	s := newSession(t, testConfig(),
		lineHost(delegate("visual", "confira a tela"), &seen, &mu,
			func(all string) bool { return strings.Contains(all, "=== thread visual") }, nil),
		func(n int, _ provider.Request) (*provider.Response, error) {
			if n == 0 {
				return use(toolUse{id: "p", name: "tirar_print", input: map[string]any{}}), nil
			}
			return say("vi a tela"), nil
		})
	if err := s.rt.opts.Registry.Register(printTool("tirar_print", "localhost/ desktop", 1)); err != nil {
		t.Fatal(err)
	}

	if _, err := s.rt.Send(context.Background(), "vai"); err != nil {
		t.Fatal(err)
	}
	var thread *Agent
	s.rt.locked(func() { thread = s.rt.threads["visual"].agent })
	history := thread.snapshot()
	if groups := imageGroups(history); len(groups) != 0 {
		t.Errorf("o thread terminou com prints na memória: %v", groups)
	}
	if !strings.Contains(resultOf(history, "p").Text, "removido ao fim da rodada") {
		t.Errorf("sem nota do print que saiu: %q", resultOf(history, "p").Text)
	}
	saved, err := s.store.Load("visual")
	if err != nil {
		t.Fatal(err)
	}
	if groups := imageGroups(saved); len(saved) == 0 || len(groups) != 0 {
		t.Errorf("o histórico gravado ainda tem prints: %v", groups)
	}
}
