package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MatheusGustav/mister/internal/isolate"
	"github.com/MatheusGustav/mister/internal/provider"
)

// fakeCapturer stands for the Manager in the worker, without a browser.
type fakeCapturer struct{ mode string }

func (f fakeCapturer) Capture(ctx context.Context, req Request) ([]Shot, time.Duration, error) {
	crash := func() {
		// Like chromedp: a panic in a goroutine of the library, out of reach.
		go func() { panic("quebrou dentro do chromedp") }()
		<-ctx.Done()
	}
	switch {
	case f.mode == "crash":
		crash()
	case f.mode == "crash-once":
		mark := os.Getenv("MISTER_BROWSER_MARK")
		if _, err := os.Stat(mark); err != nil {
			_ = os.WriteFile(mark, nil, 0o600)
			crash()
		}
	case strings.Contains(req.URL, "recusa"):
		return nil, 0, fmt.Errorf("não consegui abrir %s: nada responde nesse endereço", req.URL)
	case strings.Contains(req.URL, "demora"):
		<-ctx.Done()
		return nil, 0, ctx.Err()
	}
	shots := make([]Shot, 0, len(req.Sizes))
	for _, size := range req.Sizes {
		shots = append(shots, Shot{Size: size, Status: 200, Title: "Painel", FinalURL: req.URL,
			Images: []provider.Image{{Label: size.String(), MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}})
	}
	return shots, 2 * time.Second, nil
}

func runFakeWorker(mode string) {
	if mode == "real" {
		// The real Manager, for the integration tests.
		var cfg WorkerConfig
		if err := json.Unmarshal([]byte(os.Getenv("MISTER_BROWSER_WORKER_CONFIG")), &cfg); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := Serve(context.Background(), cfg, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	srv := isolate.NewServer(os.Stdin, os.Stdout)
	if err := serveCapturer(context.Background(), srv, fakeCapturer{mode: mode}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func newFakeRemote(t *testing.T, mode string) *Remote {
	t.Helper()
	mark := filepath.Join(t.TempDir(), "caiu")
	r := NewRemote(func() *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "MISTER_BROWSER_WORKER="+mode, "MISTER_BROWSER_MARK="+mark)
		return cmd
	}, nil)
	t.Cleanup(r.Close)
	return r
}

func TestRemote_ShotsComeBackWhole(t *testing.T) {
	r := newFakeRemote(t, "ok")
	req := Request{URL: "http://localhost:8000/", Sizes: []Size{presets["desktop"], presets["celular"]}}
	shots, waited, err := r.Capture(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if waited != 2*time.Second {
		t.Errorf("espera = %s, esperava 2s", waited)
	}
	if len(shots) != 2 || shots[1].Size != presets["celular"] || shots[0].Title != "Painel" || shots[0].Status != 200 {
		t.Fatalf("prints = %+v", shots)
	}
	if img := shots[0].Images[0]; img.MediaType != "image/png" || string(img.Data) != "\x89PNG" {
		t.Errorf("imagem = %+v", img)
	}
}

func TestRemote_ErrorOfTheBrowserKeepsItsMessage(t *testing.T) {
	r := newFakeRemote(t, "ok")
	_, _, err := r.Capture(context.Background(), Request{URL: "http://localhost:1/recusa", Sizes: []Size{presets["desktop"]}})
	if err == nil || !strings.Contains(err.Error(), "nada responde nesse endereço") {
		t.Errorf("erro = %v", err)
	}
}

func TestRemote_WorkerThatDiesOnceIsReplaced(t *testing.T) {
	r := newFakeRemote(t, "crash-once")
	shots, _, err := r.Capture(context.Background(), Request{URL: "http://localhost:8000/", Sizes: []Size{presets["desktop"]}})
	if err != nil {
		t.Fatalf("a segunda tentativa, num processo novo, deveria dar certo: %v", err)
	}
	if len(shots) != 1 {
		t.Errorf("prints = %d, esperava 1", len(shots))
	}
}

func TestRemote_WorkerThatAlwaysDiesGivesUp(t *testing.T) {
	r := newFakeRemote(t, "crash")
	_, _, err := r.Capture(context.Background(), Request{URL: "http://localhost:8000/", Sizes: []Size{presets["desktop"]}})
	if err == nil || !strings.Contains(err.Error(), "duas vezes seguidas") {
		t.Errorf("erro = %v", err)
	}
	// The Mister is still here, and so is the Remote: the next call starts another worker.
	if _, _, err := r.Capture(context.Background(), Request{URL: "http://localhost:8000/", Sizes: []Size{presets["desktop"]}}); err == nil {
		t.Error("o modo crash deveria cair de novo")
	}
}

func TestRemote_Cancel(t *testing.T) {
	r := newFakeRemote(t, "ok")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _, err := r.Capture(ctx, Request{URL: "http://localhost:8000/demora", Sizes: []Size{presets["desktop"]}})
	if err == nil || !strings.Contains(err.Error(), "foi cancelado") {
		t.Errorf("erro = %v", err)
	}
}

func TestRemote_Close(t *testing.T) {
	r := newFakeRemote(t, "ok")
	r.Close()
	_, _, err := r.Capture(context.Background(), Request{URL: "http://localhost:8000/", Sizes: []Size{presets["desktop"]}})
	if !errors.Is(err, isolate.ErrClosed) {
		t.Errorf("depois de Close: erro = %v", err)
	}
}
