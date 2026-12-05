package agent

import (
	"fmt"
	"strings"

	"github.com/MatheusGustav/mister/internal/provider"
)

// Pictures are what weighs in a conversation: each one stays in memory and
// goes back to the model on every request. Three rules keep them few:
//
//   - a newer picture of the same source (page and screen size) replaces the
//     older one at once;
//   - past imagesMax groups (the pictures of one tool result; a whole page in
//     parts is one group), only the imagesKept most recent stay. Cutting
//     several at once breaks the prompt cache once instead of on every print;
//   - a thread that finishes its round drops them all (DropImages).
//
// A removed picture leaves a note in its tool result, so the model knows it
// is gone and can take another.
const (
	imagesMax  = 6
	imagesKept = 2
)

type imagePos struct{ msg, block int }

// trimImagesLocked applies the first two rules to the whole history and
// reports whether it changed anything.
func (a *Agent) trimImagesLocked() bool {
	// The newest picture of each source, and the groups in order.
	newest := map[string]imagePos{}
	var groups []imagePos
	for i, m := range a.history {
		for j, b := range m.Blocks {
			if len(b.Images) == 0 {
				continue
			}
			groups = append(groups, imagePos{i, j})
			for _, img := range b.Images {
				if img.Source != "" {
					newest[img.Source] = imagePos{i, j}
				}
			}
		}
	}
	if len(groups) == 0 {
		return false
	}

	changed := dropImages(a.history, func(pos imagePos, img provider.Image) bool {
		latest, ok := newest[img.Source]
		return img.Source != "" && ok && latest != pos
	}, "substituído por um print mais novo da mesma página")

	// Count again: replacing may have emptied groups.
	groups = groups[:0]
	for i, m := range a.history {
		for j, b := range m.Blocks {
			if len(b.Images) > 0 {
				groups = append(groups, imagePos{i, j})
			}
		}
	}
	if len(groups) > imagesMax {
		keep := map[imagePos]bool{}
		for _, pos := range groups[len(groups)-imagesKept:] {
			keep[pos] = true
		}
		changed = dropImages(a.history, func(pos imagePos, _ provider.Image) bool {
			return !keep[pos]
		}, "removido para liberar memória") || changed
	}
	return changed
}

// DropImages removes every picture of the conversation. A thread that
// finished its round does not need them; if it works again, it takes new
// ones. The history on disk follows.
func (a *Agent) DropImages() error {
	var trimmed []provider.Message
	a.locked(func() {
		all := func(imagePos, provider.Image) bool { return true }
		if dropImages(a.history, all, "removido ao fim da rodada, para liberar memória") {
			a.refreshSizeLocked()
			trimmed = append([]provider.Message(nil), a.history...)
		}
	})
	if trimmed == nil || a.journal == nil {
		return nil
	}
	if err := a.journal.Reset(trimmed); err != nil {
		return fmt.Errorf("agente %s: %w", a.set.ID, err)
	}
	return nil
}

// dropImages removes the pictures drop picks and notes on each tool result
// what left. Messages it changes are copied, never changed in place, so a
// snapshot taken before keeps what it had. It reports whether it removed any.
func dropImages(history []provider.Message, drop func(imagePos, provider.Image) bool, why string) bool {
	changed := false
	for i, m := range history {
		var blocks []provider.Block
		for j, b := range m.Blocks {
			if len(b.Images) == 0 {
				continue
			}
			var kept []provider.Image
			var gone []string
			for _, img := range b.Images {
				if drop(imagePos{i, j}, img) {
					gone = append(gone, orDefault(img.Label, "print"))
				} else {
					kept = append(kept, img)
				}
			}
			if len(gone) == 0 {
				continue
			}
			if blocks == nil {
				blocks = append([]provider.Block(nil), m.Blocks...)
			}
			b.Images = kept
			b.Text += fmt.Sprintf("\n[print %s: %s. Tire outro se precisar ver de novo.]", why, strings.Join(gone, "; "))
			blocks[j] = b
		}
		if blocks != nil {
			m.Blocks = blocks
			history[i] = m
			changed = true
		}
	}
	return changed
}

func hasImages(m provider.Message) bool {
	for _, b := range m.Blocks {
		if len(b.Images) > 0 {
			return true
		}
	}
	return false
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
