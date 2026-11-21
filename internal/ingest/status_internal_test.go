package ingest

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRecordFailureTruncatesOnARuneBoundary(t *testing.T) {
	status := NewStatus("meter", "push")
	long := strings.Repeat("a", maxStatusErrorBytes-1) + "é" + strings.Repeat("b", 100)
	status.recordFailure(0, errors.New(long), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	got := status.Report().LastError
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "...") || len(got) > maxStatusErrorBytes+3 {
		t.Errorf("lastError = %d bytes ending %q, want valid UTF-8 of at most %d bytes ending in ...", len(got), got[len(got)-5:], maxStatusErrorBytes+3)
	}
}
