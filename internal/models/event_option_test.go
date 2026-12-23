package models

import (
	"reflect"
	"slices"
	"testing"
)

func TestMatchOptions(t *testing.T) {
	// Each existing option's ID is its position in the list, starting from 1.
	tests := []struct {
		name     string
		existing []string
		texts    []string
		wantIDs  []uint // 0 means a new option
		removed  []uint
	}{
		{"unchanged", []string{"A", "B"}, []string{"A", "B"}, []uint{1, 2}, nil},
		{"reordered", []string{"A", "B"}, []string{"B", "A"}, []uint{2, 1}, nil},
		{"added first", []string{"A", "B"}, []string{"C", "A", "B"}, []uint{0, 1, 2}, nil},
		{"removed", []string{"A", "B", "C"}, []string{"B", "C"}, []uint{2, 3}, []uint{1}},
		{"renamed", []string{"A", "B"}, []string{"A", "b"}, []uint{1, 0}, []uint{2}},
		{"all removed", []string{"A", "B"}, nil, nil, []uint{1, 2}},
		{"first options", nil, []string{"A", "B"}, []uint{0, 0}, nil},
		{"none before or after", nil, nil, nil, nil},
		{"blank skipped", []string{"A", "B"}, []string{"A", "", "B"}, []uint{1, 2}, nil},
		{"duplicates unchanged", []string{"A", "A", "B"}, []string{"A", "A", "B"}, []uint{1, 2, 3}, nil},
		{"duplicate added", []string{"A", "B"}, []string{"A", "A", "B"}, []uint{1, 0, 2}, nil},
		{"duplicate removed", []string{"A", "A", "B"}, []string{"A", "B"}, []uint{1, 3}, []uint{2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var existing []*EventOption
			for i, text := range tt.existing {
				existing = append(existing, &EventOption{ID: uint(i + 1), EventID: 7, Text: text, SortOrder: i})
			}

			options, removed := matchOptions(existing, 7, tt.texts)

			var ids []uint
			lastOrder := -1
			for _, opt := range options {
				ids = append(ids, opt.ID)
				if opt.EventID != 7 {
					t.Errorf("option %q has event ID %d, want 7", opt.Text, opt.EventID)
				}
				if opt.SortOrder <= lastOrder || opt.Text != tt.texts[opt.SortOrder] {
					t.Errorf("option %q has sort order %d for texts %q", opt.Text, opt.SortOrder, tt.texts)
				}
				lastOrder = opt.SortOrder
			}
			slices.Sort(removed)
			if !reflect.DeepEqual(ids, tt.wantIDs) {
				t.Errorf("option IDs = %v, want %v", ids, tt.wantIDs)
			}
			if !reflect.DeepEqual(removed, tt.removed) {
				t.Errorf("removed IDs = %v, want %v", removed, tt.removed)
			}
		})
	}
}
