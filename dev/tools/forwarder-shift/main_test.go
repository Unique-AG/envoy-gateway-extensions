package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	primaryIP   = "172.30.255.200"
	secondaryIP = "172.30.255.201"
)

// endpoints reads one written file back as address:port=weight entries.
func endpoints(t *testing.T, path string) (string, []string) {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // G304: a file the test itself wrote into its temporary folder.
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc struct {
		Resources []struct {
			Type      string `json:"@type"`
			Cluster   string `json:"cluster_name"`
			Endpoints []struct {
				LBEndpoints []struct {
					Endpoint struct {
						Address struct {
							SocketAddress struct {
								Address string `json:"address"`
								Port    int    `json:"port_value"`
							} `json:"socket_address"`
						} `json:"address"`
					} `json:"endpoint"`
					Weight int `json:"load_balancing_weight"`
				} `json:"lb_endpoints"`
			} `json:"endpoints"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if len(doc.Resources) != 1 || !strings.HasSuffix(doc.Resources[0].Type, "ClusterLoadAssignment") {
		t.Fatalf("%s: want one ClusterLoadAssignment, got %s", path, raw)
	}
	lb := doc.Resources[0].Endpoints[0].LBEndpoints
	out := make([]string, 0, len(lb))
	for _, e := range lb {
		a := e.Endpoint.Address.SocketAddress
		out = append(out, a.Address+":"+strconv.Itoa(a.Port)+"="+strconv.Itoa(e.Weight))
	}
	return doc.Resources[0].Cluster, out
}

func TestShift(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		weights   string
		wantHTTPS []string
		wantHTTP  []string
		wantLog   string
	}{
		{
			name: "all to the primary", weights: "100/0",
			wantHTTPS: []string{primaryIP + ":443=100"}, wantHTTP: []string{primaryIP + ":80=100"},
			wantLog: "100% to " + primaryIP + ", 0% to " + secondaryIP,
		},
		{
			name: "half and half", weights: "50/50",
			wantHTTPS: []string{primaryIP + ":443=50", secondaryIP + ":443=50"},
			wantHTTP:  []string{primaryIP + ":80=50", secondaryIP + ":80=50"},
			wantLog:   "50% to " + primaryIP + ", 50% to " + secondaryIP,
		},
		{
			name: "all to the secondary", weights: "0/100",
			wantHTTPS: []string{secondaryIP + ":443=100"}, wantHTTP: []string{secondaryIP + ":80=100"},
			wantLog: "0% to " + primaryIP + ", 100% to " + secondaryIP,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "upstream")
			var log bytes.Buffer
			if err := shift(dir, localRename(dir), primaryIP, secondaryIP, tt.weights, time.Unix(1, 0), &log); err != nil {
				t.Fatalf("shift: %v", err)
			}
			for file, want := range map[string][]string{"https.json": tt.wantHTTPS, "http.json": tt.wantHTTP} {
				cluster, got := endpoints(t, filepath.Join(dir, file))
				if strings.Join(got, ",") != strings.Join(want, ",") {
					t.Errorf("%s endpoints = %v, want %v", file, got, want)
				}
				if !strings.HasPrefix(cluster, "gateway_http") {
					t.Errorf("%s cluster = %q", file, cluster)
				}
			}
			if !strings.Contains(log.String(), tt.wantLog) {
				t.Errorf("log %q, want it to contain %q", log.String(), tt.wantLog)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 2 {
				t.Errorf("folder holds %d entries, want only the two endpoint files (no temporary file left)", len(entries))
			}
		})
	}
}

func TestShiftReplacesTheFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, w := range []string{"100/0", "0/100"} {
		if err := shift(dir, localRename(dir), primaryIP, secondaryIP, w, time.Now(), &bytes.Buffer{}); err != nil {
			t.Fatalf("shift %s: %v", w, err)
		}
	}
	if _, got := endpoints(t, filepath.Join(dir, "https.json")); strings.Join(got, ",") != secondaryIP+":443=100" {
		t.Errorf("after the second shift https.json = %v, want only the secondary", got)
	}
}

func TestShiftRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, primary, secondary, weights, want string
	}{
		{name: "both zero", primary: primaryIP, secondary: secondaryIP, weights: "0/0", want: "not both 0"},
		{name: "negative", primary: primaryIP, secondary: secondaryIP, weights: "-1/101", want: "whole numbers"},
		{name: "one number", primary: primaryIP, secondary: secondaryIP, weights: "100", want: "<primary>/<secondary>"},
		{name: "not numbers", primary: primaryIP, secondary: secondaryIP, weights: "a/b", want: "<primary>/<secondary>"},
		{name: "same address", primary: primaryIP, secondary: primaryIP, weights: "50/50", want: "their own addresses"},
		{name: "bad address", primary: "172.30.255", secondary: secondaryIP, weights: "50/50", want: "ParseAddr"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			err := shift(dir, localRename(dir), tt.primary, tt.secondary, tt.weights, time.Now(), &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("shift = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestShiftReportsAFailedRename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	failing := func(_, _ string) error { return errors.New("container gone") }
	err := shift(dir, failing, primaryIP, secondaryIP, "50/50", time.Now(), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "container gone") {
		t.Fatalf("shift = %v, want the rename error", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a failed rename left %d files, want the temporary file removed", len(entries))
	}
}
