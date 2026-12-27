package storyboard

import (
	"math"
	"testing"
)

func TestPlanDurationBandsAndInteriorSamples(t *testing.T) {
	cases := []struct {
		ms            int64
		n, cols, rows int
	}{
		{1000, 1, 1, 1},
		{7900, 7, 4, 2},
		{9999, 9, 5, 2},
		{10000, 9, 3, 3},
		{15999, 9, 3, 3},
		{16000, 16, 4, 4},
		{24999, 16, 4, 4},
		{25000, 25, 5, 5},
	}
	for _, tc := range cases {
		cols, rows, n, times, err := Plan(tc.ms, 1920, 1080)
		if err != nil {
			t.Fatalf("d=%d: %v", tc.ms, err)
		}
		if cols != tc.cols || rows != tc.rows || n != tc.n || len(times) != tc.n {
			t.Fatalf("d=%d got cols=%d rows=%d n=%d times=%d, want %d/%d/%d",
				tc.ms, cols, rows, n, len(times), tc.cols, tc.rows, tc.n)
		}
		for i, at := range times {
			if at <= 0 || at >= tc.ms {
				t.Fatalf("d=%d t%d=%d not strictly interior", tc.ms, i, at)
			}
			if i > 0 && at-times[i-1] < 1000 {
				t.Fatalf("d=%d adjacent samples %d and %d closer than 1s", tc.ms, times[i-1], at)
			}
		}
	}
	if _, _, _, _, err := Plan(999, 1920, 1080); err == nil {
		t.Fatal("under one second should not create a storyboard")
	}
}

func TestCellDimensionsPreserveDisplayAspect(t *testing.T) {
	cases := []struct {
		w, h         int
		cellW, cellH int
	}{
		{1920, 1080, 960, 540},
		{1080, 1920, 540, 960},
		{1440, 1080, 960, 720},
	}
	for _, tc := range cases {
		p, err := makePlan(30000, tc.w, tc.h)
		if err != nil {
			t.Fatal(err)
		}
		if p.cellW != tc.cellW || p.cellH != tc.cellH {
			t.Fatalf("%dx%d cell = %dx%d, want %dx%d", tc.w, tc.h, p.cellW, p.cellH, tc.cellW, tc.cellH)
		}
		if math.Abs(float64(p.cellW)/float64(p.cellH)-float64(tc.w)/float64(tc.h)) > 0.01 {
			t.Fatalf("aspect changed for %dx%d", tc.w, tc.h)
		}
	}
}
