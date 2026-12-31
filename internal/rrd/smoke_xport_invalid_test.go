package rrd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmokeWidthExportRejectsMalformedData(t *testing.T) {
	const valid = `<?xml version="1.0" encoding="ISO-8859-1"?>
<xport><meta><start>10</start><end>20</end><step>10</step><rows>2</rows><columns>4</columns>
<legend><entry>uptime</entry><entry>loss</entry><entry>median</entry><entry>ping1</entry></legend></meta>
<data><row><t>10</t><v>NaN</v><v>0</v><v>0.001</v><v>0.001</v></row>
<row><t>20</t><v>NaN</v><v>0</v><v>0.002</v><v>0.002</v></row></data></xport>`
	for name, payload := range map[string]string{
		"valid":       valid,
		"row count":   strings.Replace(valid, "<rows>2</rows>", "<rows>3</rows>", 1),
		"source":      strings.Replace(valid, "<entry>ping1</entry>", "<entry>unexpected</entry>", 1),
		"timestamp":   strings.Replace(valid, "<t>20</t>", "<t>21</t>", 1),
		"value":       strings.Replace(valid, "<v>0.002</v>", "<v>Inf</v>", 1),
		"invalid xml": valid[:len(valid)/2],
		"trailing":    valid + "<extra/>",
		"extra text":  valid + "invalid",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rrdtool")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s' '"+payload+"'\n"), 0700); err != nil {
				t.Fatal(err)
			}

			_, err := exportSmokeHistory(context.Background(), path, "/tmp/test.rrd", 0, 20, 20, 1)
			if (err == nil) != (name == "valid") {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestSmokeGraphStatisticsRejectsMalformedData(t *testing.T) {
	for name, payload := range map[string]string{
		"valid":       "20x10\n0.001\n0.001\n",
		"unknown":     "20x10\n-nan\n+nan\n",
		"wrong count": "20x10\n0.001\n",
		"infinite":    "20x10\ninf\n0.001\n",
		"negative":    "20x10\n-1\n0.001\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rrdtool")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s' '"+payload+"'\n"), 0700); err != nil {
				t.Fatal(err)
			}

			_, err := graphSmokeStatistics(context.Background(), path, "/tmp/test.rrd", 0, 20, 20, 1)
			if (err == nil) != (name == "valid" || name == "unknown") {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestSmokeDetailGraphStatisticsRejectsMalformedData(t *testing.T) {
	const valid = "20x10\n0.001\n0.001\n0.002\n0.002\n50\n0\n100\n50\n86400\n"
	for name, payload := range map[string]string{
		"valid":        valid,
		"unknown":      "20x10\n-nan\n+nan\nnan\nnan\nnan\nnan\nnan\nnan\nnan\n",
		"wrong count":  strings.TrimSuffix(valid, "86400\n"),
		"extra output": valid + "extra\n",
		"negative":     strings.Replace(valid, "0.001", "-1", 1),
		"infinite":     strings.Replace(valid, "0.001", "inf", 1),
		"loss bounds":  strings.Replace(valid, "100", "101", 1),
		"uptime":       strings.Replace(valid, "86400", "-1", 1),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rrdtool")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s' '"+payload+"'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			_, err := graphSmokeDetailStatistics(context.Background(), path, "/tmp/test.rrd", 0, 20, 20, 3)
			if (err == nil) != (name == "valid" || name == "unknown") {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
