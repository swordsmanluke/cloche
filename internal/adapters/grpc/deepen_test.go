package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/swordsmanluke/cloche/internal/ports"
)

type countingDeepener struct {
	calls int
	err   error
}

func (c *countingDeepener) Deepen(context.Context, string, *ports.PushSeed) error {
	c.calls++
	return c.err
}

func TestDeepenGate(t *testing.T) {
	ctx := context.Background()
	d := &countingDeepener{}
	g := NewDeepenGate(d)

	if ok, _ := g.BeforeFirstStep(ctx, "a1:main", "c1", "shallow", nil); ok || d.calls != 0 {
		t.Fatalf("shallow workflow deepened: calls=%d", d.calls)
	}
	if ok, err := g.BeforeFirstStep(ctx, "a1:main", "c1", "full", nil); !ok || err != nil || d.calls != 1 {
		t.Fatalf("first full: ok=%v err=%v calls=%d", ok, err, d.calls)
	}
	if ok, _ := g.BeforeFirstStep(ctx, "a1:main", "c1", "full", nil); ok || d.calls != 1 {
		t.Fatalf("second full redeepened: calls=%d", d.calls)
	}
	if ok, _ := g.BeforeFirstStep(ctx, "a2:main", "c2", "full", nil); !ok || d.calls != 2 {
		t.Fatalf("other workspace not deepened: calls=%d", d.calls)
	}
}

func TestDeepenGateFailureNotRemembered(t *testing.T) {
	d := &countingDeepener{err: errors.New("boom")}
	g := NewDeepenGate(d)
	if _, err := g.BeforeFirstStep(context.Background(), "w", "c", "full", nil); err == nil {
		t.Fatal("want error")
	}
	d.err = nil
	if ok, err := g.BeforeFirstStep(context.Background(), "w", "c", "full", nil); !ok || err != nil {
		t.Fatalf("retry after failure: ok=%v err=%v", ok, err)
	}
}
