package vault

import (
	"context"
	"errors"
	"strings"
)

func (m *management) tasks() []Task {
	tasks, _ := m.s.List(m.ctx, TaskFilter{Limit: 100, HideHeld: true})
	return tasks
}
func (m *management) taskAction(ctx context.Context, op string, in input) (any, error) {
	s := m.s
	if s.q.DB == nil {
		return nil, errors.New("database")
	}
	switch op {
	case "refuse":
		return s.Control(ctx, 0, in.ID, ActionRefuse)
	case "archive":
		return s.Control(ctx, 0, in.ID, ActionArchive)
	case "clear_preview":
		return s.previewStageClear(ctx, 0)
	case "clear_confirm", "clear_cancel":
		return s.finishStageClear(ctx, 0, in.ID, op == "clear_confirm")
	case "archive_all":
		return s.archiveAll(ctx, 0)
	case "detail":
		return s.Get(ctx, 0, in.ID)
	case "list":
		f := TaskFilter{Limit: 100, Offset: in.Offset, HideHeld: in.State == ""}
		if in.State != "" {
			f.States = []State{State(in.State)}
		}
		return s.List(ctx, f)
	case "submit":
		if s.Owner <= 0 {
			return nil, errors.New("incomplete")
		}
		src, e := parse(strings.TrimSpace(in.Value), false)
		if e != nil {
			return nil, e
		}
		return s.Submit(ctx, s.Owner, src, false)
	default:
		j, e := s.q.get(in.ID)
		if e != nil {
			return nil, e
		}
		if op == "clean" {
			return s.Clean(ctx, j.User, []string{in.ID})
		}
		return s.Control(ctx, j.User, in.ID, TaskAction(op))
	}
}
