package bot

import (
	"context"
	"strings"
)

// Handler handles one Incoming event with caller-supplied context C.
type Handler[C any] func(ctx context.Context, inc *Incoming, c C) error

type actionRoute[C any] struct {
	prefix string
	h      Handler[C]
}

// Router dispatches Incoming events to handlers.
type Router[C any] struct {
	commands map[string]Handler[C]
	actions  []actionRoute[C]
	onText   Handler[C]
	fallback Handler[C]
}

// NewRouter returns an empty router.
func NewRouter[C any]() *Router[C] {
	return &Router[C]{commands: map[string]Handler[C]{}}
}

// Command registers a handler for /name (lowercased). It panics if the name
// is already registered, since that is a programming error.
func (r *Router[C]) Command(name string, h Handler[C]) *Router[C] {
	key := strings.ToLower(name)
	if _, dup := r.commands[key]; dup {
		panic("command \"" + key + "\" already registered")
	}
	r.commands[key] = h
	return r
}

// Action registers a handler for actions starting with prefix; the longest
// matching prefix wins.
func (r *Router[C]) Action(prefix string, h Handler[C]) *Router[C] {
	r.actions = append(r.actions, actionRoute[C]{prefix, h})
	return r
}

// Text registers the free-text handler.
func (r *Router[C]) Text(h Handler[C]) *Router[C] { r.onText = h; return r }

// Fallback handles unknown commands, unmatched actions and text with no text handler.
func (r *Router[C]) Fallback(h Handler[C]) *Router[C] { r.fallback = h; return r }

func (r *Router[C]) pick(inc *Incoming) Handler[C] {
	switch inc.Kind {
	case KindCommand:
		return r.commands[inc.Name]
	case KindText:
		return r.onText
	case KindAction:
		var best *actionRoute[C]
		for i := range r.actions {
			a := &r.actions[i]
			if strings.HasPrefix(inc.Action, a.prefix) && (best == nil || len(a.prefix) > len(best.prefix)) {
				best = a
			}
		}
		if best != nil {
			return best.h
		}
	}
	return nil
}

// Handle dispatches inc. It returns false when nothing (not even the
// fallback) handled it; otherwise true plus the handler's error.
func (r *Router[C]) Handle(ctx context.Context, inc *Incoming, c C) (bool, error) {
	if inc == nil {
		return false, nil
	}
	h := r.pick(inc)
	if h == nil {
		h = r.fallback
	}
	if h == nil {
		return false, nil
	}
	return true, h(ctx, inc, c)
}
