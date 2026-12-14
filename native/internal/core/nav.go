// Package core holds the pure ReaderOS logic shared by the UI and the tests:
// navigation state machine, page layout, file classification, text search
// helpers and the notes exporter. No I/O, no hardware.
package core

// Views and tabs.
const (
	ViewLibrary  = "library"
	ViewDetail   = "detail"
	ViewReader   = "reader"
	ViewSearch   = "search"
	ViewNotes    = "notes"
	ViewSettings = "settings"

	ModeReaderOS = "readeros"
	ModeRecovery = "recovery"
)

// Tabs are the views reachable from the bottom navigation bar.
var Tabs = []string{ViewLibrary, ViewSearch, ViewNotes, ViewSettings}

var backTarget = map[string]string{
	ViewReader:   ViewDetail,
	ViewDetail:   ViewLibrary,
	ViewSearch:   ViewLibrary,
	ViewNotes:    ViewLibrary,
	ViewSettings: ViewLibrary,
	ViewLibrary:  ViewLibrary,
}

// NavParams are the parameters of the current view.
type NavParams struct {
	BookID  string
	Page    int // 0 = resume
	Segment int // -1 = resume
	Restart bool
	Focus   string // annotation id or search query to emphasise
	// Direct: the reader was opened from a list of the library, without the
	// page of the book in between. Back returns to the library.
	Direct bool
}

// NavState is the complete navigation state.
type NavState struct {
	Mode   string
	View   string
	Params NavParams
}

// NavEvent types.
const (
	EvBoot          = "BOOT_READEROS"
	EvError         = "ERROR"
	EvBack          = "BACK"
	EvTab           = "TAB"
	EvOpenBook      = "OPEN_BOOK"
	EvRead          = "READ"
	EvOpenPage      = "OPEN_PAGE"
	EvViewBookNotes = "VIEW_BOOK_NOTES"
	EvExit          = "EXIT_READEROS"
)

// NavEvent is an input to the state machine.
type NavEvent struct {
	Type      string
	Tab       string
	BookID    string
	Page      int
	Segment   int
	Restart   bool
	Confirmed bool
	Focus     string
}

// NavResult is the outcome of a transition.
type NavResult struct {
	State    NavState
	Changed  bool
	Accepted bool
	Reason   string
}

// InitialNav is the state after boot: the library, inside ReaderOS.
func InitialNav() NavState {
	return NavState{Mode: ModeReaderOS, View: ViewLibrary, Params: NavParams{Segment: -1}}
}

func isTab(v string) bool {
	for _, t := range Tabs {
		if t == v {
			return true
		}
	}
	return false
}

// ShowsTabBar reports whether the bottom navigation bar is visible in a view.
func ShowsTabBar(view string) bool { return isTab(view) }

func navOK(s NavState, view string, p NavParams, force bool) NavResult {
	return NavResult{
		State:    NavState{Mode: ModeReaderOS, View: view, Params: p},
		Changed:  view != s.View || s.Mode != ModeReaderOS || force,
		Accepted: true,
	}
}

func navReject(s NavState, reason string) NavResult {
	return NavResult{State: s, Reason: reason}
}

// Transition computes the next navigation state.
//
// Main path: library -> detail -> reader. Back never leaves ReaderOS; the
// recovery base is only reachable through a confirmed EXIT event fired from
// the settings view.
func Transition(s NavState, ev NavEvent) NavResult {
	if ev.Type == "" {
		return navReject(s, "invalid-event")
	}
	if s.Mode == ModeRecovery {
		if ev.Type == EvBoot {
			return NavResult{State: InitialNav(), Changed: true, Accepted: true}
		}
		return navReject(s, "in-recovery")
	}
	none := NavParams{Segment: -1}
	switch ev.Type {
	case EvBoot, EvError:
		// Any failure inside ReaderOS lands on the library root, never elsewhere.
		return navOK(s, ViewLibrary, none, true)
	case EvBack:
		target, ok := backTarget[s.View]
		if !ok {
			target = ViewLibrary
		}
		if target == s.View {
			return NavResult{State: s, Accepted: true, Reason: "at-root"}
		}
		if target == ViewDetail && !s.Params.Direct {
			return navOK(s, ViewDetail, NavParams{BookID: s.Params.BookID, Segment: -1}, false)
		}
		return navOK(s, ViewLibrary, none, false)
	case EvTab:
		if !isTab(ev.Tab) {
			return navReject(s, "unknown-tab")
		}
		if !isTab(s.View) {
			return navReject(s, "tabs-unavailable")
		}
		if ev.Tab == s.View {
			// Re-selecting the notes tab clears a per-book filter.
			if s.View == ViewNotes && s.Params.BookID != "" {
				return navOK(s, ViewNotes, none, true)
			}
			return NavResult{State: s, Accepted: true, Reason: "same-tab"}
		}
		return navOK(s, ev.Tab, none, false)
	case EvOpenBook:
		if ev.BookID == "" {
			return navReject(s, "missing-book")
		}
		if s.View != ViewLibrary && s.View != ViewSearch && s.View != ViewNotes {
			return navReject(s, "illegal-transition")
		}
		return navOK(s, ViewDetail, NavParams{BookID: ev.BookID, Segment: -1}, false)
	case EvRead:
		if s.View != ViewDetail {
			return navReject(s, "illegal-transition")
		}
		if s.Params.BookID == "" {
			return navReject(s, "missing-book")
		}
		return navOK(s, ViewReader, NavParams{BookID: s.Params.BookID, Page: ev.Page, Segment: ev.Segment, Restart: ev.Restart}, false)
	case EvOpenPage:
		// Jump straight to a page from a search hit or an annotation, or open
		// what a list of the library shows (a game record) where it was left.
		if ev.BookID == "" {
			return navReject(s, "missing-book")
		}
		if s.View != ViewSearch && s.View != ViewNotes && s.View != ViewDetail && s.View != ViewLibrary {
			return navReject(s, "illegal-transition")
		}
		return navOK(s, ViewReader, NavParams{BookID: ev.BookID, Page: ev.Page, Segment: ev.Segment, Focus: ev.Focus, Direct: s.View == ViewLibrary}, false)
	case EvViewBookNotes:
		if s.View != ViewDetail {
			return navReject(s, "illegal-transition")
		}
		return navOK(s, ViewNotes, NavParams{BookID: s.Params.BookID, Segment: -1}, false)
	case EvExit:
		if s.View != ViewSettings {
			return navReject(s, "exit-only-from-settings")
		}
		if !ev.Confirmed {
			return navReject(s, "exit-not-confirmed")
		}
		return NavResult{State: NavState{Mode: ModeRecovery, View: ViewLibrary, Params: none}, Changed: true, Accepted: true}
	}
	return navReject(s, "unknown-event")
}
