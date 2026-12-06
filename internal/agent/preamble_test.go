package agent

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

var preambleDay = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

func TestHostPreamble_ModelAndGit(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	// A branch without commits does not answer to rev-parse: commit first.
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	got := hostPreamble(AgentMeta{Root: repo, Model: "modelo-x", Branch: currentBranch(context.Background(), repo)}, true, preambleDay)
	want := "Projeto: " + repo + "\nBranch: main\nModelo: modelo-x\nData: 06/12/2026"
	if got != want {
		t.Errorf("com git:\n%s\nquero:\n%s", got, want)
	}

	plain := t.TempDir()
	got = hostPreamble(AgentMeta{Root: plain, Model: "modelo-x", Branch: currentBranch(context.Background(), plain)}, isGitRepo(context.Background(), plain), preambleDay)
	want = "Projeto: " + plain + "\nGit: a pasta não é um repositório git (para delegar, passe o caminho do repositório em 'repositorio')\nModelo: modelo-x\nData: 06/12/2026"
	if got != want {
		t.Errorf("sem git:\n%s\nquero:\n%s", got, want)
	}
	if strings.Contains(got, "Branch") {
		t.Error("sem git não deve haver linha de branch")
	}

	fresh := t.TempDir()
	if out, err := exec.Command("git", "-C", fresh, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	ctx := context.Background()
	if b := currentBranch(ctx, fresh); b != "" {
		t.Errorf("sem commit o Branch fica vazio, veio %q", b)
	}
	got = hostPreamble(AgentMeta{Root: fresh, Model: "modelo-x", Branch: currentBranch(ctx, fresh)}, isGitRepo(ctx, fresh), preambleDay)
	want = "Projeto: " + fresh + "\nGit: repositório sem nenhum commit (delegar precisa de pelo menos um)\nModelo: modelo-x\nData: 06/12/2026"
	if got != want {
		t.Errorf("sem commit:\n%s\nquero:\n%s", got, want)
	}
}

func TestThreadPreamble_Model(t *testing.T) {
	t.Parallel()
	meta := AgentMeta{Root: "/p-wt-a", Branch: "wt/a", Model: "modelo-y", Task: "Pedido: faça"}
	got := threadPreamble(meta, "/p", preambleDay)
	want := "Pasta: /p-wt-a (branch wt/a)\nProjeto principal: /p (não mexa nele)\nModelo: modelo-y\nData: 06/12/2026\n\nPedido: faça"
	if got != want {
		t.Errorf("preâmbulo do thread:\n%s\nquero:\n%s", got, want)
	}
}
