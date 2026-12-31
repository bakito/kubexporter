package progress

import (
	"image/color"
	"os"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// Styles are the styles shared by all terminal output, so the different progress
// modes and the printed sections look the same.
type Styles struct {
	// Primary and PrimaryLight are the colors of the progress bars.
	Primary      color.Color
	PrimaryLight color.Color
	// Empty is the color of the not yet filled part of a progress bar.
	Empty color.Color
	// Accent, Secondary and Warning are additional colors used by the full screen view.
	Accent    color.Color
	Secondary color.Color
	Warning   color.Color
	// OnPrimary is the text color on a primary colored background.
	OnPrimary color.Color
	// Green and Red are the colors of the Success and the Error style.
	Green color.Color
	Red   color.Color

	Title   lipgloss.Style
	Main    lipgloss.Style
	Label   lipgloss.Style
	Details lipgloss.Style
	Error   lipgloss.Style
	Success lipgloss.Style
}

var (
	stylesOnce    sync.Once
	defaultStyles Styles
)

// DefaultStyles returns the styles matching the color capabilities of the terminal
// stdout is attached to. NO_COLOR and terminals with a limited palette are respected:
// lipgloss styles are not downsampled when rendered to a string, so this has to be done here.
func DefaultStyles() Styles {
	stylesOnce.Do(func() {
		defaultStyles = NewStyles(colorprofile.Detect(os.Stdout, os.Environ()))
	})
	return defaultStyles
}

// NewStyles creates the styles for the given color profile.
func NewStyles(profile colorprofile.Profile) Styles {
	if profile <= colorprofile.ASCII {
		// no colors and no attributes at all
		plain := lipgloss.NewStyle()
		return Styles{Title: plain, Main: plain, Label: plain, Details: plain, Error: plain, Success: plain}
	}
	c := func(hex string) color.Color {
		return profile.Convert(lipgloss.Color(hex))
	}
	return Styles{
		Primary:      c("#316CE6"),
		PrimaryLight: c("#6B89E8"),
		Empty:        c("#5F5F5F"),
		Accent:       c("#2BC0D0"),
		Secondary:    c("#A58BF0"),
		Warning:      c("#E5A50A"),
		OnPrimary:    c("#FFFFFF"),
		Green:        c("#30A46C"),
		Red:          c("#E5484D"),
		Title:        lipgloss.NewStyle().Bold(true).Foreground(c("#316CE6")),
		Main:         lipgloss.NewStyle().Bold(true),
		Label:        lipgloss.NewStyle().Foreground(c("#8A8A8A")),
		Details:      lipgloss.NewStyle().Foreground(c("#8A8A8A")),
		Error:        lipgloss.NewStyle().Foreground(c("#E5484D")),
		Success:      lipgloss.NewStyle().Foreground(c("#30A46C")),
	}
}
