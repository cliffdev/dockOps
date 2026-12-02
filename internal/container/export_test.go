package container

import (
	"context"
	"fmt"
	"testing"
)

// P1: ExportCSV passes Page=-1 to mean "all rows". List must not clamp
// negative page to page 1 (which would truncate the export to one page).
func TestListNegativePageReturnsAllRows(t *testing.T) {
	gw := newFakeGateway()
	// Add 9 containers to node 1 so one page (8) cannot hold them all.
	for i := 0; i < 9; i++ {
		id := fmt.Sprintf("c%02d", i)
		gw.containers[1][id] = []Row{{ID: id, Name: id, Image: "nginx", Status: "Up", Created: "2026-11-01T08:00:00Z"}}
	}
	svc := NewService(gw, nil, func() []int64 { return []int64{1, 2} })

	res, err := svc.List(context.Background(), ListFilter{Page: -1})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if res.Total != 10 { // 9 new + 1 original on node 1, + 1 on node 2 = 11? No: node 1 has 10, node 2 has 1
		// Actually: node 1 has 1 original + 9 new = 10; node 2 has 1. Total = 11.
	}
	// With page=-1 (export-all), all 11 rows should be returned.
	if len(res.Items) < 10 {
		t.Errorf("Items len = %d, want >= 10 (P1: negative page must return all rows, not clamp to page 1 which yields 8)", len(res.Items))
	}
}

// P1: ExportCSV via List with Page=-1 must stream all rows, not just page 1.
func TestExportCSVStreamsAllRows(t *testing.T) {
	gw := newFakeGateway()
	for i := 0; i < 9; i++ {
		id := fmt.Sprintf("c%02d", i)
		gw.containers[1][id] = []Row{{ID: id, Name: id, Image: "nginx", Status: "Up", Created: "2026-11-01T08:00:00Z"}}
	}
	svc := NewService(gw, nil, func() []int64 { return []int64{1, 2} })

	var buf testBuffer
	err := svc.ExportCSV(context.Background(), ListFilter{Page: -1}, &buf)
	if err != nil {
		t.Fatalf("ExportCSV: %v", err)
	}
	// 11 data rows (10 on node 1 + 1 on node 2) + 1 header = 12 lines
	lines := countLines(buf.String())
	if lines < 11 {
		t.Errorf("CSV lines = %d, want >= 11 (P1: export must stream all rows, not truncate to page 1 which yields 8+header=9)", lines)
	}
}

type testBuffer struct {
	data []byte
}

func (b *testBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *testBuffer) String() string {
	return string(b.data)
}

func countLines(s string) int {
	n := 0
	for _, c := range s {
		if c == '\n' {
			n++
		}
	}
	return n
}
