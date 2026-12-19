package tui

import "github.com/charmbracelet/lipgloss"

type palette struct {
	User, Agent, Dim, Tool, Err, OK, Sys lipgloss.Style
	StatusBar, FeedTitle, Border         lipgloss.Style
	Heading, Key, Name, OnMark, OffMark  lipgloss.Style
	Glyph, Rule, Time                    lipgloss.Style
	markdown                             mdTheme
}

func darkPalette() palette {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	cyan := lipgloss.Color("14")
	p := palette{
		User:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")),
		Agent:     lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
		Dim:       dim,
		Tool:      lipgloss.NewStyle().Foreground(lipgloss.Color("13")),
		Err:       lipgloss.NewStyle().Foreground(lipgloss.Color("9")),
		OK:        lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		Sys:       lipgloss.NewStyle().Foreground(lipgloss.Color("11")),
		StatusBar: lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("15")),
		FeedTitle: lipgloss.NewStyle().Bold(true).Foreground(cyan),
		Border:    lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, true, false, false).BorderForeground(lipgloss.Color("238")),
		Heading:   lipgloss.NewStyle().Bold(true).Foreground(cyan),
		Key:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")),
		Name:      lipgloss.NewStyle().Foreground(lipgloss.Color("252")),
		OnMark:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10")),
		OffMark:   lipgloss.NewStyle().Foreground(lipgloss.Color("240")),
		Glyph:     lipgloss.NewStyle().Foreground(cyan),
		Rule:      lipgloss.NewStyle().Foreground(lipgloss.Color("238")),
		Time:      dim,
	}
	p.markdown = defaultMDTheme()
	return p
}

func lightPalette() palette {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	teal := lipgloss.Color("6")
	p := palette{
		User:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4")),
		Agent:     lipgloss.NewStyle().Foreground(lipgloss.Color("0")),
		Dim:       dim,
		Tool:      lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
		Err:       lipgloss.NewStyle().Foreground(lipgloss.Color("1")),
		OK:        lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		Sys:       lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		StatusBar: lipgloss.NewStyle().Background(lipgloss.Color("254")).Foreground(lipgloss.Color("0")),
		FeedTitle: lipgloss.NewStyle().Bold(true).Foreground(teal),
		Border:    lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, true, false, false).BorderForeground(lipgloss.Color("250")),
		Heading:   lipgloss.NewStyle().Bold(true).Foreground(teal),
		Key:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4")),
		Name:      lipgloss.NewStyle().Foreground(lipgloss.Color("235")),
		OnMark:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("2")),
		OffMark:   lipgloss.NewStyle().Foreground(lipgloss.Color("248")),
		Glyph:     lipgloss.NewStyle().Foreground(teal),
		Rule:      lipgloss.NewStyle().Foreground(lipgloss.Color("250")),
		Time:      dim,
	}
	p.markdown = mdTheme{
		Heading:   p.Heading,
		Strong:    lipgloss.NewStyle().Bold(true),
		Emphasis:  lipgloss.NewStyle().Italic(true),
		Code:      lipgloss.NewStyle().Foreground(teal),
		CodeBlock: lipgloss.NewStyle().Foreground(lipgloss.Color("235")),
		CodeRule:  dim,
		Quote:     dim,
		Bullet:    p.Glyph,
		Rule:      p.Rule,
		Link:      lipgloss.NewStyle().Foreground(teal).Underline(true),
		URL:       dim,
		TableHead: lipgloss.NewStyle().Bold(true),
		TableLine: p.Rule,
	}
	return p
}

var pal = func() palette {
	if lipgloss.HasDarkBackground() {
		return darkPalette()
	}
	return lightPalette()
}()

var (
	cUser          = pal.User
	cAgent         = pal.Agent
	cDim           = pal.Dim
	cTool          = pal.Tool
	cErr           = pal.Err
	cOK            = pal.OK
	cSys           = pal.Sys
	statusBarStyle = pal.StatusBar
	feedTitleStyle = pal.FeedTitle
	paneBorder     = pal.Border

	cHeading = pal.Heading
	cKey     = pal.Key
	cName    = pal.Name
	cOnMark  = pal.OnMark
	cOffMark = pal.OffMark

	chatGutter = 2
	chatPad    = lipgloss.NewStyle().MarginLeft(chatGutter)
)
