package workspace

import (
	"fmt"
	"slices"
)

// TaskIndex always describes a single snapshot, before search or status filters.
type TaskIndex map[string]Task

func IndexTasks(tasks []Task) TaskIndex {
	index := make(TaskIndex, len(tasks))
	for _, t := range tasks {
		index[t.ID] = t
	}
	return index
}

// Missing and cross-project links share an error. Never resolve a title or name
// a target in an error until its project has been checked.
func (index TaskIndex) target(t Task, id string) (Task, error) {
	target, ok := index[id]
	if !ok || target.System != t.System {
		return Task{}, ValidationError{"dependency target not found in project " + t.System}
	}
	return target, nil
}

func (index TaskIndex) Unfinished(t Task) ([]Task, error) {
	var pending []Task
	for _, id := range t.BlockedBy {
		target, err := index.target(t, id)
		if err != nil {
			return nil, err
		}
		if target.State != "done" {
			pending = append(pending, target)
		}
	}
	return pending, nil
}

func (index TaskIndex) linked(t Task) bool {
	if t.Parent != "" || len(t.BlockedBy) > 0 {
		return true
	}
	for _, other := range index {
		if other.System == t.System && (other.Parent == t.ID || slices.Contains(other.BlockedBy, t.ID)) {
			return true
		}
	}
	return false
}

// Parentage and dependency are separate graphs. A parent may depend on its child.
func (index TaskIndex) checkCycles(parent bool) error {
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(Task) error
	visit = func(t Task) error {
		if done[t.ID] {
			return nil
		}
		if visiting[t.ID] {
			return ValidationError{"task links cannot refer to themselves or form a cycle"}
		}
		visiting[t.ID] = true
		ids := t.BlockedBy
		if parent {
			ids = nil
			if t.Parent != "" {
				ids = []string{t.Parent}
			}
		}
		for _, id := range ids {
			target, err := index.target(t, id)
			if err != nil {
				return err
			}
			if err := visit(target); err != nil {
				return err
			}
		}
		delete(visiting, t.ID)
		done[t.ID] = true
		return nil
	}
	for _, t := range index {
		if err := visit(t); err != nil {
			return err
		}
	}
	return nil
}

type claimConflict struct{ reason string }

func (e claimConflict) Error() string        { return e.reason }
func (e claimConflict) Is(target error) bool { return target == ErrConflict }

// Validate transitions separately from invariants. A prerequisite may reopen
// while an existing owner holds the slot. Releasing it must still be possible.
func validateCandidate(before, after TaskIndex) error {
	active := map[string]string{}
	for _, t := range after {
		old := before[t.ID]
		if old.ID != "" && old.System != t.System && (before.linked(old) || after.linked(t)) {
			return ValidationError{"clear incoming and outgoing links before changing project"}
		}
		if err := ValidateTaskWorkflow(t, nil); err != nil {
			return err
		}
		if t.State == "active" {
			if active[t.System] != "" {
				return ValidationError{"project " + t.System + " already has an active task"}
			}
			active[t.System] = t.ID
		}
		if t.State == "done" && t.manualWait() {
			return ValidationError{"clear the manual wait before closing"}
		}
		if t.State == "active" && old.State != "active" {
			if t.manualWait() {
				return ValidationError{"clear the manual wait before claiming"}
			}
			pending, err := after.Unfinished(t)
			if err != nil {
				return err
			}
			if len(pending) > 0 {
				return claimConflict{fmt.Sprintf("Cannot claim yet. Prerequisite %s is %s. Complete it first.", pending[0].ID, pending[0].State)}
			}
		}
	}
	if err := after.checkCycles(false); err != nil {
		return err
	}
	return after.checkCycles(true)
}

// A single edit should never disclose or depend on unrelated private projects.
func validateEdit(tasks []Task, old, next Task) error {
	before := make(TaskIndex)
	for _, t := range tasks {
		if t.System == next.System || t.System == old.System {
			before[t.ID] = t
		}
	}
	after := make(TaskIndex, len(before)+1)
	for id, t := range before {
		after[id] = t
	}
	after[next.ID] = next
	return validateCandidate(before, after)
}
