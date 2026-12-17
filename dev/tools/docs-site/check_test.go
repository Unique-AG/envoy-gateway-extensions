package main

import (
	"io"
	"strings"
	"testing"
)

func TestCheckAcceptsASoundSite(t *testing.T) {
	t.Parallel()
	public := writeRepo(t, map[string]string{
		"index.html": `<html><head><link rel="stylesheet" href="/base/css/a.css"><link rel="canonical" href="https://example.com/x">` +
			`<script src="/base/js/a.js"></script></head><body>` +
			`<a href="/base/docs/">docs</a> <a href="docs/#intro">intro</a> <a href="https://elsewhere.example/">out</a>` +
			`<a href="mailto:a@b.c">m</a> <a href="#">top</a> <a href="#top">top</a> <a href="/base/">home</a>` +
			`<img srcset="/base/img/a.png 1x, /base/img/a.png 2x" src="/base/img/a.png"></body></html>`,
		"docs/index.html": `<h2 id="intro">Intro</h2><a href="../">up</a> <a href="#x">x</a><a id="x"></a>`,
		"css/a.css":       "body{background:url(/base/img/a.png)}",
		"js/a.js":         "",
		"img/a.png":       "png",
	})
	var out strings.Builder
	if err := runCheck(public, "/base", "", &out); err != nil {
		t.Fatalf("runCheck() = %v", err)
	}
	if !strings.Contains(out.String(), "checked 2 pages") {
		t.Errorf("output = %q", out.String())
	}
}

func TestCheckReportsEveryKindOfProblem(t *testing.T) {
	t.Parallel()
	public := writeRepo(t, map[string]string{
		"index.html": `<a href="/base/missing/">gone</a> <a href="docs/#nothing">anchor</a> <a href="/elsewhere/">outside</a>` +
			`<script src="https://cdn.example/x.js"></script><link rel="stylesheet" href="//fonts.example/f.css">` +
			`<img srcset="https://img.example/a.png 1x"><iframe src="http://frame.example/"></iframe>` +
			`<link rel="preload" href="https://cdn.example/y.woff2"><a href="a%zz">bad</a>`,
		"docs/index.html": `<p>nothing</p>`,
		"css/a.css":       `@import url("https://fonts.example/f.css"); body{background:url(https://img.example/a.png)}`,
	})
	err := runCheck(public, "/base", "", io.Discard)
	if err == nil {
		t.Fatal("runCheck() = nil, want problems")
	}
	for _, want := range []string{
		`"/base/missing/" points at nothing`,
		`no anchor nothing in docs/index.html`,
		`"/elsewhere/" is outside the base path /base/`,
		"<script> makes the browser request https://cdn.example/x.js",
		"<link> makes the browser request //fonts.example/f.css",
		"<img> makes the browser request https://img.example/a.png",
		"<iframe> makes the browser request http://frame.example/",
		"<link> makes the browser request https://cdn.example/y.woff2",
		`"a%zz" is not a valid link`,
		"css/a.css: the stylesheet loads something from another host",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

func TestCheckLeavesOtherVersionsUnresolved(t *testing.T) {
	t.Parallel()
	public := writeRepo(t, map[string]string{
		"index.html": `<a href="/root/0.1.0/">other</a> <a href="/root/next/">self</a> <a href="/root/next">bare</a> <a href="/root/0.1.0">other bare</a> <a href="/elsewhere/">outside</a>`,
	})
	err := runCheck(public, "/root/next/", normalizeSiteRoot("/root"), io.Discard)
	if err == nil || strings.Contains(err.Error(), "/root/0.1.0/") || !strings.Contains(err.Error(), `"/elsewhere/" is outside the base path`) {
		t.Errorf("runCheck() = %v, want only the link outside the site root reported", err)
	}
	if err := runCheck(public, "/root/next/", "", io.Discard); err == nil || !strings.Contains(err.Error(), `"/root/0.1.0/" is outside`) {
		t.Errorf("runCheck() without a site root = %v, want the sibling version reported", err)
	}
}

func TestCheckNeedsASite(t *testing.T) {
	t.Parallel()
	if err := runCheck("", "/", "", io.Discard); err == nil {
		t.Error("runCheck() without a folder = nil, want an error")
	}
	if err := runCheck(t.TempDir()+"/missing", "/", "", io.Discard); err == nil {
		t.Error("runCheck() of a missing folder = nil, want an error")
	}
}
