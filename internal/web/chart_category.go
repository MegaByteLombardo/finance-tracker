package web

import (
	"strconv"
	"strings"
	"time"
)

// CategoryChartView is the multi-series category evolution chart laid out on
// the server with integer geometry on the same 1000x240 canvas as the net-worth
// chart (TD-070). No floats are used anywhere here.
type CategoryChartView struct {
	Width  int
	Height int

	Series   []CategoryChartSeries
	Markers  []CategoryChartMarker
	Days     []CategoryChartDay
	YTicks   []ChartYTick
	XTicks   []ChartXTick
	DayTicks string

	ZeroY       int
	HasZeroLine bool

	StartLabel string
	EndLabel   string
	MaxLabel   string

	HasData bool
	GapDays int
}

// CategoryChartSeries is one category line broken into complete segments.
type CategoryChartSeries struct {
	CategoryID   int64
	CategoryName string
	ColorIndex   int
	Segments     []ChartSegment
}

// CategoryChartMarker marks a peak or a drop/low on a category series.
type CategoryChartMarker struct {
	CategoryName string
	ColorIndex   int
	Kind         string // "peak" or "drop"
	Symbol       string // "▲" or "▼"
	X            int
	Y            int
	LeftPercent  string
	TopPercent   string
	Label        string
}

// CategoryChartDay is one calendar day as the multi-series tooltip shows it.
type CategoryChartDay struct {
	X     int                     `json:"x"`
	Date  string                  `json:"d"`
	Items []CategoryChartDayValue `json:"items"`
}

// CategoryChartDayValue is one category's pre-formatted value on a given day.
type CategoryChartDayValue struct {
	ColorIndex int    `json:"c"`
	Name       string `json:"n"`
	Y          int    `json:"y"`
	Value      string `json:"v,omitempty"`
	Complete   bool   `json:"ok"`
	Tag        string `json:"tag,omitempty"`
}

// BuildCategoryHistoryChart lays out all selected categories onto a single
// shared Y-axis starting at zero.
func BuildCategoryHistoryChart(history CategoryHistory) CategoryChartView {
	return BuildCategoryHistoryChartLang(history, DefaultLang)
}

func BuildCategoryHistoryChartLang(history CategoryHistory, lang Lang) CategoryChartView {
	view := CategoryChartView{
		Width:   chartWidth,
		Height:  chartHeight,
		GapDays: history.IncompleteDays,
	}
	if len(history.Series) == 0 {
		return view
	}

	numDays := 0
	var dates []time.Time
	for _, s := range history.Series {
		if len(s.Points) > numDays {
			numDays = len(s.Points)
			dates = make([]time.Time, numDays)
			for i, pt := range s.Points {
				dates[i] = pt.Date
			}
		}
	}
	if numDays == 0 {
		return view
	}

	view.StartLabel = shortDate(lang, dates[0])
	view.EndLabel = shortDate(lang, dates[numDays-1])

	var (
		minMinor, maxMinor int64
		maxFormatted       string
		found              bool
	)
	for _, s := range history.Series {
		for _, pt := range s.Points {
			if !pt.Complete {
				continue
			}
			if !found || pt.AmountMinor < minMinor {
				minMinor = pt.AmountMinor
			}
			if !found || pt.AmountMinor > maxMinor {
				maxMinor = pt.AmountMinor
				maxFormatted = pt.AmountFormatted
			}
			found = true
		}
	}

	x := func(i int) int {
		if numDays == 1 {
			return chartWidth / 2
		}
		return i * chartWidth / (numDays - 1)
	}
	view.XTicks, view.DayTicks = xAxisDatesLang(dates, x, lang)

	if !found {
		return view
	}
	view.HasData = true
	view.MaxLabel = formatAmountString(maxFormatted) + " " + history.BaseCurrencyCode

	bottom, top, step := yScale(minMinor, maxMinor, history.BaseMinorUnit)
	y := func(v int64) int { return scaleY(v, bottom, top) }

	view.ZeroY = y(0)
	view.HasZeroLine = bottom < 0
	wholeUnits := step%pow10(history.BaseMinorUnit) == 0
	for v := bottom; ; v += step {
		ty := y(v)
		view.YTicks = append(view.YTicks, ChartYTick{
			Y:          ty,
			Label:      axisLabel(v, history.BaseMinorUnit, wholeUnits),
			TopPercent: percent(ty, chartHeight),
			Zero:       v == 0,
		})
		if v >= top {
			break
		}
	}

	view.Days = make([]CategoryChartDay, numDays)
	for i := 0; i < numDays; i++ {
		view.Days[i] = CategoryChartDay{
			X:     x(i),
			Date:  shortDate(lang, dates[i]),
			Items: make([]CategoryChartDayValue, 0, len(history.Series)),
		}
	}

	for _, s := range history.Series {
		cs := CategoryChartSeries{
			CategoryID:   s.CategoryID,
			CategoryName: s.CategoryName,
			ColorIndex:   s.ColorIndex,
		}

		dropIdx := -1
		if s.HasMaxDrop {
			dropIdx = s.MaxDrop.DayIndex
		} else if s.HasLow && s.LowDayIndex != s.PeakDayIndex {
			dropIdx = s.LowDayIndex
		}

		var run []int
		flush := func() {
			if len(run) == 0 {
				return
			}
			cs.Segments = append(cs.Segments, categorySegmentFor(run, s.Points, x, y))
			run = run[:0]
		}

		for i := 0; i < numDays && i < len(s.Points); i++ {
			pt := s.Points[i]
			item := CategoryChartDayValue{
				ColorIndex: s.ColorIndex,
				Name:       s.CategoryName,
				Complete:   pt.Complete,
			}
			if pt.Complete {
				run = append(run, i)
				item.Y = y(pt.AmountMinor)
				item.Value = formatAmountString(pt.AmountFormatted) + " " + history.BaseCurrencyCode
				switch {
				case s.HasPeak && i == s.PeakDayIndex:
					item.Tag = T(lang, "cat_chart.tag_peak")
				case s.HasMaxDrop && i == s.MaxDrop.DayIndex:
					item.Tag = T(lang, "cat_chart.tag_drop")
				case s.HasLow && i == s.LowDayIndex:
					item.Tag = T(lang, "cat_chart.tag_low")
				}
			} else {
				flush()
			}
			view.Days[i].Items = append(view.Days[i].Items, item)
		}
		flush()

		if s.HasPeak && s.PeakDayIndex >= 0 && s.PeakDayIndex < len(s.Points) && s.Points[s.PeakDayIndex].Complete {
			mx := x(s.PeakDayIndex)
			my := y(s.PeakMinor)
			view.Markers = append(view.Markers, CategoryChartMarker{
				CategoryName: s.CategoryName,
				ColorIndex:   s.ColorIndex,
				Kind:         "peak",
				Symbol:       "▲",
				X:            mx,
				Y:            my,
				LeftPercent:  percent(mx, chartWidth),
				TopPercent:   percent(my, chartHeight),
				Label:        s.CategoryName + " · " + T(lang, "cat_chart.marker_peak") + ": " + formatAmountString(s.PeakFormatted) + " " + history.BaseCurrencyCode + " (" + shortDate(lang, s.PeakDate) + ")",
			})
		}
		if dropIdx >= 0 && dropIdx < len(s.Points) && s.Points[dropIdx].Complete && (!s.HasPeak || dropIdx != s.PeakDayIndex) {
			pt := s.Points[dropIdx]
			mx := x(dropIdx)
			my := y(pt.AmountMinor)
			label := s.CategoryName + " · " + T(lang, "cat_chart.marker_low") + ": " + formatAmountString(pt.AmountFormatted) + " " + history.BaseCurrencyCode + " (" + shortDate(lang, pt.Date) + ")"
			if s.HasMaxDrop && dropIdx == s.MaxDrop.DayIndex {
				label = s.CategoryName + " · " + T(lang, "cat_chart.marker_max_drop") + ": " + formatAmountString(s.MaxDrop.DeltaFormatted) + " " + history.BaseCurrencyCode
				if s.MaxDrop.Percent.Defined {
					label += " (" + s.MaxDrop.Percent.Formatted + "%)"
				}
				label += " (" + shortDate(lang, s.MaxDrop.Date) + ")"
			}
			view.Markers = append(view.Markers, CategoryChartMarker{
				CategoryName: s.CategoryName,
				ColorIndex:   s.ColorIndex,
				Kind:         "drop",
				Symbol:       "▼",
				X:            mx,
				Y:            my,
				LeftPercent:  percent(mx, chartWidth),
				TopPercent:   percent(my, chartHeight),
				Label:        label,
			})
		}

		view.Series = append(view.Series, cs)
	}

	return view
}

// categorySegmentFor builds an SVG polyline path for one unbroken run of
// complete days. Unlike the single-series net-worth chart, no area fill is
// emitted so overlapping category lines stay legible.
func categorySegmentFor(run []int, points []CategoryDayPoint, x func(int) int, y func(int64) int) ChartSegment {
	if len(run) == 1 {
		i := run[0]
		return ChartSegment{Dot: true, DotX: x(i), DotY: y(points[i].AmountMinor)}
	}
	var line strings.Builder
	for k, i := range run {
		if k == 0 {
			line.WriteString("M")
		} else {
			line.WriteString(" L")
		}
		line.WriteString(strconv.Itoa(x(i)))
		line.WriteByte(' ')
		line.WriteString(strconv.Itoa(y(points[i].AmountMinor)))
	}
	return ChartSegment{Line: line.String()}
}
