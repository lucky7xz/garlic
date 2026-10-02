package domain

import (
	"slices"
	"testing"
)

// The global list reaches every bulb, and a bulb's own list adds to it.
func TestGetBoardOptionsMergesIgnore(t *testing.T) {
	cfg := Config{
		Ignore:    []string{"venv", "node_modules"},
		FullBulbs: []BulbConfig{{Path: "/x/epics"}},
		SemiBulbs: []BulbConfig{{Path: "/x/scripts", Ignore: []string{"dist"}}},
	}
	opts := cfg.GetBoardOptions()

	if got := opts[0].Ignore; !slices.Equal(got, []string{"venv", "node_modules"}) {
		t.Errorf("full bulb ignore = %v", got)
	}
	if got := opts[1].Ignore; !slices.Equal(got, []string{"venv", "node_modules", "dist"}) {
		t.Errorf("semi bulb ignore = %v", got)
	}
	if len(cfg.Ignore) != 2 {
		t.Errorf("merging changed the global list: %v", cfg.Ignore)
	}
}
