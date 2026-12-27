package agents

import (
	"fmt"
	"slices"
	"strings"

	"yardr.dev/yardr/internal/store"
)

// checkUsage holds each entry of h's usage to reading a line: one that reads
// none, or a wrong number without saying so, is refused.
func checkUsage(h store.Harness) error {
	if len(h.Usage) > 0 && h.Model == nil && (h.Reads == nil || h.Reads.Whole == nil) {
		return fmt.Errorf("usage: without a model source or reads.whole there is nothing to read it from")
	}
	for i, u := range h.Usage {
		if err := checkUsageEntry(u); err != nil {
			return fmt.Errorf("usage: entry %d: %w", i+1, err)
		}
	}
	return nil
}

// checkUsageEntry holds one entry of a usage to what yardr can go by.
func checkUsageEntry(s store.UsageSource) error {
	if _, ok := store.AtUnit(s.AtUnit); !ok {
		return fmt.Errorf("at_unit %q is none of s, ms, us", s.AtUnit)
	}
	switch {
	case s.Usage == "":
		return fmt.Errorf("usage is needed, the path to the counts its lines hold")
	case s.Input == "" && s.Output == "" && s.CacheRead == "" && s.CacheWrite == "":
		return fmt.Errorf("none of input, output, cache_read and cache_write names a field, so there is nothing to count")
	case s.Read != "" && s.Read != "last" && s.Read != "sum":
		return fmt.Errorf("read %q is neither last nor sum", s.Read)
	case s.Key != "" && s.Read != "sum":
		return fmt.Errorf("key counts one line for each of its values under read: sum, and this entry does not sum")
	case s.CacheInInput && s.Input == "":
		return fmt.Errorf("cache_in_input names no input to take the cache off")
	case s.CacheInInput && s.CacheRead == "":
		return fmt.Errorf("cache_in_input names no cache_read to take off input")
	}
	// A part that is empty or holds a space or a "+" would name no field: the
	// count would be short of it and say nothing.
	for _, c := range []struct{ count, fields string }{
		{"input", s.Input}, {"output", s.Output}, {"cache_read", s.CacheRead}, {"cache_write", s.CacheWrite},
	} {
		if c.fields == "" {
			continue
		}
		for _, part := range strings.Split(c.fields, " + ") {
			if slices.Contains(strings.Split(part, "."), "") || strings.ContainsAny(part, " +") {
				return fmt.Errorf(`%s %q: name a field, a path of keys joined by dots, or several joined by " + "`, c.count, c.fields)
			}
		}
	}
	return nil
}
