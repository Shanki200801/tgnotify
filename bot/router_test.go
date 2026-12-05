package bot

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func cmdInc(name, args string) *Incoming {
	return &Incoming{Transport: "telegram", Chat: "42", From: "me", Kind: KindCommand, Name: name, Args: args}
}
func actInc(a string) *Incoming {
	return &Incoming{Transport: "telegram", Chat: "42", From: "me", Kind: KindAction, Action: a,
		Ref: MessageRef{Transport: "telegram", Chat: "42", IDs: []int64{1}}, AckID: "q"}
}
func txtInc(s string) *Incoming {
	return &Incoming{Transport: "telegram", Chat: "42", From: "me", Kind: KindText, Text: s}
}

type rctx struct{ n int }

func TestRouterCommandDispatchPassesIncomingAndCtx(t *testing.T) {
	var seen [][2]interface{}
	r := NewRouter[rctx]().Command("digest", func(_ context.Context, inc *Incoming, c rctx) error {
		seen = append(seen, [2]interface{}{inc.Args, c.n})
		return nil
	})
	ok, err := r.Handle(context.Background(), cmdInc("digest", "now"), rctx{1})
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !reflect.DeepEqual(seen, [][2]interface{}{{"now", 1}}) {
		t.Fatal(seen)
	}
}

func TestRouterActionLongestPrefixWins(t *testing.T) {
	var seen []string
	h := func(s string) Handler[struct{}] {
		return func(context.Context, *Incoming, struct{}) error { seen = append(seen, s); return nil }
	}
	r := NewRouter[struct{}]().Action("rem:", h("short")).Action("rem:take:", h("long"))
	_, _ = r.Handle(context.Background(), actInc("rem:take:b12"), struct{}{})
	_, _ = r.Handle(context.Background(), actInc("rem:snooze"), struct{}{})
	if !reflect.DeepEqual(seen, []string{"long", "short"}) {
		t.Fatal(seen)
	}
}

func TestRouterTextHandler(t *testing.T) {
	var got string
	r := NewRouter[struct{}]().Text(func(_ context.Context, inc *Incoming, _ struct{}) error { got = inc.Text; return nil })
	ok, _ := r.Handle(context.Background(), txtInc("buy milk"), struct{}{})
	if !ok || got != "buy milk" {
		t.Fatal(ok, got)
	}
}

func TestRouterFallback(t *testing.T) {
	var seen []string
	r := NewRouter[struct{}]().
		Command("lc", func(context.Context, *Incoming, struct{}) error { seen = append(seen, "lc"); return nil }).
		Fallback(func(_ context.Context, inc *Incoming, _ struct{}) error {
			seen = append(seen, string(inc.Kind))
			return nil
		})
	ok1, _ := r.Handle(context.Background(), cmdInc("nope", ""), struct{}{})
	ok2, _ := r.Handle(context.Background(), actInc("x:y"), struct{}{})
	if !ok1 || !ok2 || !reflect.DeepEqual(seen, []string{"command", "action"}) {
		t.Fatal(ok1, ok2, seen)
	}
}

func TestRouterNoHandlerNoFallbackReturnsFalse(t *testing.T) {
	r := NewRouter[struct{}]()
	if ok, _ := r.Handle(context.Background(), cmdInc("nope", ""), struct{}{}); ok {
		t.Fatal("cmd")
	}
	if ok, _ := r.Handle(context.Background(), txtInc("hi"), struct{}{}); ok {
		t.Fatal("text")
	}
}

func TestRouterDuplicateCommandPanics(t *testing.T) {
	r := NewRouter[struct{}]().Command("LC", func(context.Context, *Incoming, struct{}) error { return nil })
	defer func() {
		v := recover()
		if v == nil || !strings.Contains(v.(string), "lc") {
			t.Fatalf("recover %v", v)
		}
	}()
	r.Command("lc", func(context.Context, *Incoming, struct{}) error { return nil })
}

func TestRouterHandlerErrorPropagates(t *testing.T) {
	boom := errors.New("boom")
	r := NewRouter[struct{}]().Text(func(context.Context, *Incoming, struct{}) error { return boom })
	ok, err := r.Handle(context.Background(), txtInc("x"), struct{}{})
	if !ok || !errors.Is(err, boom) {
		t.Fatal(ok, err)
	}
}
