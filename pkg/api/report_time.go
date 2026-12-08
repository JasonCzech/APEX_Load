package api

import (
	"strings"
	"time"
)

// The export time rule (EX5.4, open decision 3): a composed export states
// times in the viewer's zone, which the browser sends as an IANA name
// (ComposeRequest.time_zone), and names that zone; every server-only render
// (the GET report routes, the CLI, scheduled reports) states UTC. Every time
// value and time column names its zone.

// reportTimeLocation is the zone a report's times are stated in.
func reportTimeLocation(report *RunArchiveReport) *time.Location {
	if report == nil || report.TimeLocation == nil {
		return time.UTC
	}
	return report.TimeLocation
}

// reportTimeIsUTC says the zone is UTC (or reads as it).
func reportTimeIsUTC(location *time.Location) bool {
	return location == nil || location == time.UTC || location.String() == "UTC"
}

// reportZoneAbbreviation is the zone's abbreviation at a moment ("CDT"),
// "UTC" for UTC.
func reportZoneAbbreviation(location *time.Location, at time.Time) string {
	if reportTimeIsUTC(location) {
		return "UTC"
	}
	if at.IsZero() {
		at = time.Now()
	}
	return at.In(location).Format("MST")
}

// formatReportDateTimeIn states a moment to the second in the zone, naming
// it: "Nov 28, 2026, 3:03:20 PM CST".
func formatReportDateTimeIn(t time.Time, location *time.Location) string {
	if reportTimeIsUTC(location) {
		return formatReportDateTime(t)
	}
	return t.In(location).Format("Jan 2, 2006, 3:04:05 PM") + " " + reportZoneAbbreviation(location, t)
}

// reportTimeValue reads a template's time argument.
func reportTimeValue(value any) (time.Time, bool) {
	switch typed := value.(type) {
	case time.Time:
		return typed, !typed.IsZero()
	case *time.Time:
		if typed != nil && !typed.IsZero() {
			return *typed, true
		}
	}
	return time.Time{}, false
}

// Time states a moment in the report's zone, naming the zone; "Not
// recorded" for no time.
func (d *runArchiveHTMLReportData) Time(value any) string {
	t, ok := reportTimeValue(value)
	if !ok {
		return "Not recorded"
	}
	return formatReportDateTimeIn(t, reportTimeLocation(d.Report))
}

// Clock is a time of day within the run in the report's zone, for a column
// whose header names the zone (TimeZoneLabel).
func (d *runArchiveHTMLReportData) Clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(reportTimeLocation(d.Report)).Format("15:04:05")
}

// TimeZoneLabel names the report's zone for a time column's header: the IANA
// zone ("America/Chicago"), which holds across a daylight-saving change
// within the column, or "UTC".
func (d *runArchiveHTMLReportData) TimeZoneLabel() string {
	return reportZoneName(reportTimeLocation(d.Report))
}

// reportZoneName is a zone as a column header names it.
func reportZoneName(location *time.Location) string {
	if reportTimeIsUTC(location) {
		return "UTC"
	}
	return location.String()
}

// TimeZoneNote says which zone a viewer-zone report states its times in, and
// the generated moment in UTC, for the header; empty for a UTC report.
func (d *runArchiveHTMLReportData) TimeZoneNote() string {
	location := reportTimeLocation(d.Report)
	if reportTimeIsUTC(location) {
		return ""
	}
	return "Times are in " + strings.ReplaceAll(location.String(), "_", " ") + " (" + reportZoneAbbreviation(location, d.GeneratedAt) + "); generated " + formatReportDateTime(d.GeneratedAt) + "."
}
