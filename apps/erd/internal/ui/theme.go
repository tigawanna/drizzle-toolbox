package ui

import (
	"image/color"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// The two palettes: grey surfaces with Drizzle's lime for what is selected or
// ready to press. The five chart colours tint table headers.

func darkTheme() fluidui.Theme {
	t := fluidui.NeutralDark()
	return paint(t, palette{
		surface: 0x16181d, card: 0x1d2026, raised: 0x24272e, subtle: 0x2b2f37,
		text: 0xeceef2, quiet: 0x9ba2af, border: 0x31353e, field: 0x454b58,
		action: 0xc5f74f, onAction: 0x16181d,
		chart: [5]uint32{0x6ea8fe, 0x5bc8af, 0xe0b35c, 0xf08a9b, 0xb29bf5},
	})
}

func lightTheme() fluidui.Theme {
	t := fluidui.NeutralLight()
	return paint(t, palette{
		surface: 0xf3f4f6, card: 0xffffff, raised: 0xffffff, subtle: 0xeceef1,
		text: 0x1b1e24, quiet: 0x626977, border: 0xdcdfe4, field: 0xb9bec8,
		action: 0x4a760d, onAction: 0xffffff,
		chart: [5]uint32{0x2f6fd6, 0x1c8a74, 0xa8701a, 0xc2415a, 0x7350d0},
	})
}

type palette struct {
	surface, card, raised, subtle, text, quiet, border, field, action, onAction uint32

	chart [5]uint32
}

func paint(t fluidui.Theme, p palette) fluidui.Theme {
	rgb := func(hex uint32) color.NRGBA { return fluidui.RGB(hex) }
	t.Background, t.Foreground = rgb(p.surface), rgb(p.text)
	t.Card, t.CardForeground = rgb(p.card), rgb(p.text)
	t.Popover, t.PopoverForeground = rgb(p.raised), rgb(p.text)
	t.Primary, t.PrimaryForeground = rgb(p.action), rgb(p.onAction)
	t.Secondary, t.SecondaryForeground = rgb(p.subtle), rgb(p.text)
	t.Muted, t.MutedForeground = rgb(p.subtle), rgb(p.quiet)
	t.Accent, t.AccentForeground = rgb(p.subtle), rgb(p.text)
	t.Border, t.Input, t.Ring = rgb(p.border), rgb(p.field), rgb(p.action)
	for i, hex := range p.chart {
		t.Chart[i] = rgb(hex)
	}
	t.Radius = 8
	return t
}
