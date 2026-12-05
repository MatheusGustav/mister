package ram

import (
	"errors"
	"math"
	"strings"
	"testing"
)

const gb = 1 << 30

func TestParseMeminfo(t *testing.T) {
	sys, err := parseMeminfo(strings.NewReader("MemTotal:        8000000 kB\nMemFree:          100000 kB\nMemAvailable:    2000000 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if sys.Total != 8000000<<10 || sys.Available != 2000000<<10 {
		t.Errorf("leitura errada: %+v", sys)
	}
	if _, err := parseMeminfo(strings.NewReader("MemTotal: 10 kB\n")); err == nil {
		t.Error("sem MemAvailable deveria dar erro")
	}
}

func TestLimit(t *testing.T) {
	machine := System{Total: 10 * gb, Available: 4 * gb}
	cases := []struct {
		name string
		mb   int
		sys  System
		err  error
		want int64
	}{
		{"o config manda", 512, machine, nil, 512 << 20},
		{"automático: 30% da máquina", 0, machine, nil, 3 * gb},
		{"automático nunca abaixo do mínimo", 0, System{Total: 512 << 20, Available: 1}, nil, minLimit},
		{"máquina ilegível: sem teto", 0, System{}, errors.New("sem /proc"), 0},
	}
	for _, c := range cases {
		if got := Limit(c.mb, c.sys, c.err); got != c.want {
			t.Errorf("%s: %d, quero %d", c.name, got, c.want)
		}
	}
}

func TestGuard_Check(t *testing.T) {
	roomy := func() (System, error) { return System{Total: 8 * gb, Available: 4 * gb}, nil }
	cases := []struct {
		name   string
		limit  int64
		used   uint64
		need   uint64
		system func() (System, error)
		want   string
	}{
		{"com folga", 1 * gb, 100 << 20, 50 << 20, roomy, ""},
		{"processo perto do teto", 1 * gb, 900 << 20, 0, roomy, "do teto"},
		{"o thread novo não cabe no teto", 1 * gb, 700 << 20, 200 << 20, roomy, "do teto"},
		{"sem teto, o processo não barra", math.MaxInt64, 100 * gb, 0, roomy, ""},
		{"máquina sem RAM livre", 1 * gb, 100 << 20, 0, func() (System, error) {
			return System{Total: 8 * gb, Available: 500 << 20}, nil
		}, "RAM livre"},
		{"o thread novo esgotaria a máquina", 1 * gb, 100 << 20, 600 << 20, func() (System, error) {
			return System{Total: 8 * gb, Available: 1 * gb}, nil
		}, "RAM livre"},
		{"máquina ilegível não barra", 1 * gb, 100 << 20, 0, func() (System, error) {
			return System{}, errors.New("sem /proc")
		}, ""},
	}
	for _, c := range cases {
		g := &Guard{Limit: c.limit, FreeMin: 0.10, Used: func() uint64 { return c.used }, System: c.system}
		err := g.Check(c.need)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: recusou sem motivo: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: erro = %v, quero %q", c.name, err, c.want)
		}
	}
}

func TestGuard_ReclaimsBeforeSayingNo(t *testing.T) {
	used := uint64(900 << 20)
	reclaims := 0
	g := &Guard{
		Limit:   1 * gb,
		FreeMin: 0.10,
		Used:    func() uint64 { return used },
		System:  func() (System, error) { return System{Total: 8 * gb, Available: 4 * gb}, nil },
		Reclaim: func() { reclaims++; used = 100 << 20 },
	}
	if err := g.Check(0); err != nil {
		t.Fatalf("depois da limpeza havia espaço, mas recusou: %v", err)
	}
	if reclaims != 1 {
		t.Errorf("limpou %d vezes, quero 1", reclaims)
	}

	// Right after, a new shortage is answered without another collection.
	used = 900 << 20
	if err := g.Check(0); err == nil {
		t.Error("sem limpeza nova, deveria recusar")
	}
	if reclaims != 1 {
		t.Errorf("limpou de novo cedo demais: %d vezes", reclaims)
	}
}

func TestUsed_MeasuresTheProcess(t *testing.T) {
	if Used() == 0 {
		t.Error("o processo não pode estar usando 0 bytes")
	}
}
