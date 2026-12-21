//go:build linux

package main

import "testing"

func TestRoundedRectsCoverWindowWithoutCorners(t *testing.T) {
	rects := roundedRects(100, 40, 10)
	area := 0
	for _, r := range rects {
		if r[0] < 0 || r[1] < 0 || r[0]+r[2] > 100 || r[1]+r[3] > 40 {
			t.Fatalf("rect outside window %v", r)
		}
		area += r[2] * r[3]
	}
	if area >= 100*40 || area < 100*40-4*10*10 {
		t.Fatalf("shape area %d", area)
	}
	if rects[0][0] == 0 {
		t.Fatal("top row not inset at the corner")
	}
}
