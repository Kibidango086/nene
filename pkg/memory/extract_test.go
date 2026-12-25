package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nene-agent/nene/pkg/model"
)

func TestParseExtraction(t *testing.T) {
	ops := ParseExtraction("```json\n[{\"operation\":\"add\",\"content\":\"User is a Go developer\",\"durability\":\"permanent\"},{\"operation\":\"delete\",\"content\":\"old job\"}]\n```")
	if len(ops) != 2 {
		t.Fatalf("got %d ops: %#v", len(ops), ops)
	}
	if ops[0].Operation != "add" || ops[0].Durability != "permanent" || ops[1].Operation != "delete" {
		t.Errorf("unexpected ops: %#v", ops)
	}
	if ops := ParseExtraction(`["NO_MEMORY"]`); len(ops) != 0 {
		t.Errorf("NO_MEMORY should yield no ops: %#v", ops)
	}
	if ops := ParseExtraction("not json"); ops != nil {
		t.Errorf("garbage should yield nil: %#v", ops)
	}
}

func TestExtractorAndApply(t *testing.T) {
	ctx := context.Background()
	m := newTestMemory(t)

	// Seed a memory to delete.
	old, err := m.Store(ctx, &StoreRequest{Content: "User works as a teacher", UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a duplicate target for dedup on add.
	if _, err := m.Store(ctx, &StoreRequest{Content: "User is a Go developer", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}

	provider := model.ProviderFunc(func(ctx context.Context, req *model.Request) (*model.Response, error) {
		if len(req.Messages) == 0 || !strings.Contains(req.Messages[0].Content, "transcript text") {
			return nil, errors.New("unexpected prompt")
		}
		return &model.Response{Choices: []model.Choice{{
			Message: model.Message{
				Role: "assistant",
				Content: `[{"operation":"add","content":"User is a Go developer","durability":"permanent"},` +
					`{"operation":"add","content":"User is learning Japanese","durability":"temporary"},` +
					`{"operation":"delete","content":"User works as a teacher"}]`,
			},
		}}}, nil
	})
	ex := &Extractor{Provider: provider, Model: "test"}
	ops, err := ex.Extract(ctx, "transcript text")
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(ops) != 3 {
		t.Fatalf("ops = %#v", ops)
	}

	created, deleted, err := ApplyExtracted(ctx, m, Scope{UserID: "u1"}, ops, ApplyOptions{TTLDays: 7})
	if err != nil {
		t.Fatalf("ApplyExtracted: %v", err)
	}
	if len(created) != 1 || created[0].Content != "User is learning Japanese" || created[0].Durability != DurabilityTemporary {
		t.Errorf("created = %#v", created)
	}
	if len(deleted) != 1 || deleted[0].ID != old.ID {
		t.Errorf("deleted = %#v", deleted)
	}
	if got, _ := m.Get(ctx, old.ID); got != nil {
		t.Error("deleted memory still present")
	}
}
