package core

import "math"

// Segment is a viewport-sized window onto the rendering of a page.
type Segment struct {
	Index       int
	Top         float64 // offset inside the scaled page, in pixels
	Height      float64
	OffsetY     float64 // where the window is placed on screen
	TopFrac     float64
	BottomFrac  float64
	OverlapPrev float64
}

// Layout maps one PDF page onto the screen.
type Layout struct {
	Mode     string // "book" or "score"
	Scale    float64
	ScaledW  float64
	ScaledH  float64
	OffsetX  float64 // of the page's left edge; negative when the page is wider than the screen
	ViewW    float64 // width of the screen
	Segments []Segment
}

// Dims are the inputs of a layout computation.
type Dims struct {
	PageW, PageH float64
	ViewW, ViewH float64
}

func wholePage(mode string, d Dims) Layout {
	scale := math.Min(d.ViewW/d.PageW, d.ViewH/d.PageH)
	sw, sh := d.PageW*scale, d.PageH*scale
	return Layout{
		Mode: mode, Scale: scale, ScaledW: sw, ScaledH: sh, OffsetX: (d.ViewW - sw) / 2, ViewW: d.ViewW,
		Segments: []Segment{{Index: 0, Top: 0, Height: sh, OffsetY: (d.ViewH - sh) / 2, TopFrac: 0, BottomFrac: 1}},
	}
}

// ScoreOptions tune the piano score layout.
type ScoreOptions struct {
	Count           int
	MinStepRatio    float64
	MinOverlapRatio float64
}

// DefaultScoreOptions: three overlapping parts per page.
var DefaultScoreOptions = ScoreOptions{Count: 3, MinStepRatio: 0.12, MinOverlapRatio: 0.08}

// ScoreLayout scales the page to the full viewport width and cuts it into
// vertically overlapping windows (three for A4 / US Letter).
//
// The first window starts at the top of the page, the last one ends at the
// bottom, the ones in between are evenly distributed. Every window is a full
// viewport tall, so neighbours share an overlap band: a system cut by one
// window is shown complete in the next.
func ScoreLayout(d Dims, o ScoreOptions) Layout {
	if o.Count == 0 {
		o = DefaultScoreOptions
	}
	fit := d.ViewW / d.PageW
	if d.PageH*fit <= d.ViewH+0.5 {
		return wholePage("score", d)
	}
	return Layout{Mode: "score", Scale: fit, ScaledW: d.ViewW, ScaledH: d.PageH * fit, ViewW: d.ViewW,
		Segments: strips(d.PageH*fit, d.ViewH, o)}
}

// strips cuts a page that is scaledH pixels tall into windows of the
// viewport's height (see ScoreLayout).
func strips(scaledH, viewH float64, o ScoreOptions) []Segment {
	travel := scaledH - viewH
	n := o.Count
	if n < 2 {
		n = 2
	}
	// Very short overflow: three windows would barely move, use two.
	for n > 2 && travel/float64(n-1) < o.MinStepRatio*viewH {
		n--
	}
	// Very tall page: add windows until neighbours overlap enough.
	for viewH-travel/float64(n-1) < o.MinOverlapRatio*viewH {
		n++
	}
	step := travel / float64(n-1)
	segs := make([]Segment, n)
	for i := range segs {
		top := step * float64(i)
		if i == n-1 {
			top = travel
		}
		overlap := 0.0
		if i > 0 {
			overlap = viewH - step
		}
		segs[i] = Segment{Index: i, Top: top, Height: viewH, TopFrac: top / scaledH, BottomFrac: (top + viewH) / scaledH, OverlapPrev: overlap}
	}
	return segs
}

// The enlargement of a book, in percent of its plain layout.
const (
	MinBookZoom  = 100
	MaxBookZoom  = 180
	BookZoomStep = 10
)

// ClampBookZoom brings a stored enlargement into the allowed range.
func ClampBookZoom(z int) int {
	if z < MinBookZoom {
		return MinBookZoom
	}
	if z > MaxBookZoom {
		return MaxBookZoom
	}
	return z
}

// bookStrips: the windows of a book page that is taller than the screen.
// As few as show everything; neighbours share a band of at least 4% of the
// screen, so that a line cut by one window is whole in the next.
var bookStrips = ScoreOptions{Count: 2, MinStepRatio: 0, MinOverlapRatio: 0.04}

// maxBookPixels bounds the rendering of one page (the renderer refuses more
// than 16 million pixels, and three pages are kept in memory).
const maxBookPixels = 13e6

// ReadLayout places a page of a book on the screen.
//
// The plain layout (zoom 100) shows the whole page on an upright screen. On
// a screen that lies on its side that would leave the page small between two
// white bands, so there the page is as wide as the screen and is read in
// windows from top to bottom: two for the usual page.
//
// zoom enlarges that, up to MaxBookZoom percent. A page that is then wider
// than the screen is shown around cx (0..1 of its width; the edges of the
// page stop the window); one that is taller is cut into windows as above.
func ReadLayout(d Dims, zoom int, cx float64) Layout {
	scale := math.Min(d.ViewW/d.PageW, d.ViewH/d.PageH)
	if d.ViewW > d.ViewH {
		scale = d.ViewW / d.PageW
	}
	scale *= float64(ClampBookZoom(zoom)) / 100
	if px := d.PageW * d.PageH * scale * scale; px > maxBookPixels {
		scale *= math.Sqrt(maxBookPixels / px)
	}
	sw, sh := d.PageW*scale, d.PageH*scale
	l := Layout{Mode: "book", Scale: scale, ScaledW: sw, ScaledH: sh, ViewW: d.ViewW, OffsetX: math.Max(0, (d.ViewW-sw)/2)}
	if sw > d.ViewW+0.5 {
		l.OffsetX = -math.Min(math.Max(0, cx*sw-d.ViewW/2), sw-d.ViewW)
	}
	if sh <= d.ViewH+0.5 {
		l.Segments = []Segment{{Index: 0, Top: 0, Height: sh, OffsetY: (d.ViewH - sh) / 2, TopFrac: 0, BottomFrac: 1}}
		return l
	}
	l.Segments = strips(sh, d.ViewH, bookStrips)
	return l
}

// ComputeLayout picks the layout for a content type.
func ComputeLayout(mode string, d Dims) Layout {
	if mode == "score" {
		return ScoreLayout(d, DefaultScoreOptions)
	}
	return ReadLayout(d, MinBookZoom, 0.5)
}

// Position is a reading position: 1-based page, 0-based segment.
type Position struct{ Page, Segment int }

// Step is the result of moving one step forwards or backwards.
type Step struct {
	Position
	Moved       bool
	Edge        string // "", "first" or "last"
	PageChanged bool
}

// StepPosition moves through (page, segment) positions.
func StepPosition(pos Position, dir, pageCount int, segmentCountOf func(page int) int) Step {
	segs := segmentCountOf(pos.Page)
	if segs < 1 {
		segs = 1
	}
	if dir > 0 {
		if pos.Segment < segs-1 {
			return Step{Position: Position{pos.Page, pos.Segment + 1}, Moved: true}
		}
		if pos.Page < pageCount {
			return Step{Position: Position{pos.Page + 1, 0}, Moved: true, PageChanged: true}
		}
		return Step{Position: pos, Edge: "last"}
	}
	if pos.Segment > 0 {
		return Step{Position: Position{pos.Page, pos.Segment - 1}, Moved: true}
	}
	if pos.Page > 1 {
		prev := segmentCountOf(pos.Page - 1)
		if prev < 1 {
			prev = 1
		}
		return Step{Position: Position{pos.Page - 1, prev - 1}, Moved: true, PageChanged: true}
	}
	return Step{Position: pos, Edge: "first"}
}

// TapZone maps a tap (normalized 0..1 screen coordinates) to an action.
// Books:  left 30% -> prev, right 30% -> next, middle -> menu.
// Scores: the middle third from top to bottom -> menu (as for books: a tap
// near the top or in the centre opens the toolbar); beside it, below / right
// of the anti-diagonal -> next, above / left of it -> prev.
func TapZone(mode string, nx, ny float64) string {
	if mode == "score" {
		dx, dy := nx-0.5, ny-0.5
		if math.Abs(dx) < 0.17 {
			return "menu"
		}
		if dx+dy >= 0 {
			return "next"
		}
		return "prev"
	}
	if nx < 0.3 {
		return "prev"
	}
	if nx > 0.7 {
		return "next"
	}
	return "menu"
}

// ProgressPercent is the reading progress for a position.
func ProgressPercent(pos Position, pageCount, segCount int) int {
	if pageCount <= 0 {
		return 0
	}
	if segCount < 1 {
		segCount = 1
	}
	done := float64(pos.Page-1) + float64(pos.Segment+1)/float64(segCount)
	p := int(math.Round(done / float64(pageCount) * 100))
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}
