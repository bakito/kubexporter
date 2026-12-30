package progress

import (
	"testing"

	"github.com/mattn/go-runewidth"
)

func TestFit(t *testing.T) {
	tests := []struct {
		value string
		width int
		want  string
	}{
		{"Pod", 6, "Pod   "},
		{"Pod", 3, "Pod"},
		{"apps.Deployment", 8, "apps.De…"},
		{"Pod", 0, ""},
	}
	for _, tt := range tests {
		got := Fit(tt.value, tt.width)
		if got != tt.want {
			t.Errorf("Fit(%q, %d) = %q, want %q", tt.value, tt.width, got, tt.want)
		}
		if runewidth.StringWidth(got) != max(tt.width, 0) {
			t.Errorf("Fit(%q, %d) has width %d", tt.value, tt.width, runewidth.StringWidth(got))
		}
	}
}

func TestFitLabelWidth(t *testing.T) {
	tests := []struct {
		name                 string
		wanted, width, fixed int
		want                 int
	}{
		{"unknown terminal width", 60, 0, 40, 60},
		{"wide terminal", 30, 200, 40, 30},
		{"narrow terminal", 60, 80, 40, 30},
		{"very narrow terminal", 60, 40, 40, MinLabelWidth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FitLabelWidth(tt.wanted, tt.width, tt.fixed); got != tt.want {
				t.Errorf("FitLabelWidth() = %d, want %d", got, tt.want)
			}
		})
	}
}
