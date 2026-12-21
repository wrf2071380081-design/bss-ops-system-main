package api

import (
	"strings"
	"testing"
)

func TestSubmissionReportName(t *testing.T) {
	for _, name := range []string{"timings.PDF", "cells.XlSx", "data.csv", "code.JSON", "frame.PNG", "shot.JpG", "shot.jpeg", "info.txt", "info.log", "snippet.HTML", "report.DOCX"} {
		if !validSubmissionReportName(name) {
			t.Errorf("allowed filename rejected: %q", name)
		}
	}
	for _, name := range []string{"../escape.pdf", "scope\\escape.txt", "file.pdf.exe", "noextension", "file\r.json", strings.Repeat("x", 255) + ".log"} {
		if validSubmissionReportName(name) {
			t.Errorf("invalid report filename accepted: %q", name)
		}
	}
}
