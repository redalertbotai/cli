package ast

import (
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestExtractJavaAnnotationsAndRouteHints(t *testing.T) {
	src := []byte(`package com.example.api.entrypoint.advice;

import org.springframework.web.bind.annotation.ExceptionHandler;

@org.springframework.web.bind.annotation.RestControllerAdvice
@ControllerAdvice
public class ErrorAdvice {
    @ExceptionHandler(RuntimeException.class)
    public String handle() { return "/v1/errors"; }

    @RequestMapping("/v1/backoffice")
    public String route() { return "x"; }

    String hidden = "/has space";
    String interp = "/tpl";
}
`)
	got, err := Extract("src/main/java/com/example/api/entrypoint/advice/ErrorAdvice.java", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantAnn := []string{"ControllerAdvice", "ExceptionHandler", "RequestMapping", "RestControllerAdvice"}
	if !reflect.DeepEqual(got.Annotations, wantAnn) {
		t.Errorf("Annotations = %v, want %v", got.Annotations, wantAnn)
	}
	wantRoutes := []string{"/v1/backoffice", "/v1/errors", "/tpl"}
	if !reflect.DeepEqual(got.RouteHints, []string{"/tpl", "/v1/backoffice", "/v1/errors"}) {
		t.Errorf("RouteHints = %v, want sorted %v", got.RouteHints, wantRoutes)
	}
	if got.Role != domain.RoleEntrypoint {
		t.Errorf("Role = %q, want entrypoint (path segment /entrypoint/ applies)", got.Role)
	}
}

func TestExtractPythonDecoratorsAndRouteHints(t *testing.T) {
	src := []byte(`from fastapi import FastAPI

app = FastAPI()

@app.middleware("http")
async def tag(request, call_next):
    return await call_next(request)

@app.exception_handler(ValueError)
async def bad(request, exc):
    return "/err"

@app.get("/users")
def list_users():
    return "/users/items"
`)
	got, err := Extract("app/main.py", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantAnn := []string{"app.exception_handler", "app.get", "app.middleware"}
	if !reflect.DeepEqual(got.Annotations, wantAnn) {
		t.Errorf("Annotations = %v, want %v", got.Annotations, wantAnn)
	}
	if !reflect.DeepEqual(got.RouteHints, []string{"/err", "/users", "/users/items"}) {
		t.Errorf("RouteHints = %v", got.RouteHints)
	}
}

func TestExtractJSRouteHintsSkipInterpolation(t *testing.T) {
	src := []byte("import { Injectable } from '@nestjs/common';\n" +
		"@UseGuards(AuthGuard)\n" +
		"export class C {}\n" +
		"const a = '/api/v1/users';\n" +
		"const b = `/api/${id}`;\n" +
		"const c = `/static/logo`;\n" +
		"const d = 'plain text';\n")
	got, err := Extract("src/users/users.controller.ts", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if !contains(got.Annotations, "UseGuards") {
		t.Errorf("Annotations = %v, want UseGuards", got.Annotations)
	}
	if !reflect.DeepEqual(got.RouteHints, []string{"/api/v1/users", "/static/logo"}) {
		t.Errorf("RouteHints = %v, want [/api/v1/users /static/logo]", got.RouteHints)
	}
}

func TestExtractGoRouteHintsOnly(t *testing.T) {
	src := []byte(`package handler

import "net/http"

var routes = map[string]string{"a": "/v1/health", "b": "/v1/" + "x", "c": "not/route"}

func Ok(w http.ResponseWriter, r *http.Request) {}
`)
	got, err := Extract("internal/handler/ok.go", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Annotations != nil {
		t.Errorf("Go Annotations = %v, want nil", got.Annotations)
	}
	// "/v1/" is a standalone literal starting with "/" and is kept; the
	// concatenated "x" operand does not start with "/" and is not a hint.
	if !reflect.DeepEqual(got.RouteHints, []string{"/v1/", "/v1/health"}) {
		t.Errorf("RouteHints = %v, want [/v1/ /v1/health]", got.RouteHints)
	}
}

func TestRouteLiteralRules(t *testing.T) {
	cases := map[string]string{
		`"/ok"`:         "/ok",
		`"/"`:           "",
		"`/tpl`":        "/tpl",
		`"/a${b}"`:      "",
		`"no-slash"`:    "",
		`"/a\nb"`:       "",
		`"/with sp"`:    "",
		`"/users/{id}"`: "/users/{id}",
		`""`:            "",
	}
	for in, want := range cases {
		if got := routeLiteral(in); got != want {
			t.Errorf("routeLiteral(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnnotationAndRouteHintLimits(t *testing.T) {
	var b strings.Builder
	b.WriteString("package x\n\n")
	for i := 0; i < 30; i++ {
		b.WriteString(`var _ = "/r` + string(rune('a'+i%26)) + strings.Repeat("x", i) + `"` + "\n")
	}
	long := "/" + strings.Repeat("y", domain.MaxRouteHintLen+5)
	b.WriteString(`var _ = "` + long + `"` + "\n")
	got, err := Extract("x.go", []byte(b.String()))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(got.RouteHints) > domain.MaxRouteHints {
		t.Fatalf("RouteHints len = %d, want <= %d", len(got.RouteHints), domain.MaxRouteHints)
	}
	for _, h := range got.RouteHints {
		if len([]rune(h)) > domain.MaxRouteHintLen {
			t.Errorf("route hint %q exceeds %d runes", h, domain.MaxRouteHintLen)
		}
	}
}

func TestAnnotationsDedupSortAndDeterminism(t *testing.T) {
	src := []byte(`package x

import "github.com/spf13/cobra"

var _ = "/b"
var _ = "/a"
var _ = "/a"
`)
	first, err := Extract("x.go", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if !reflect.DeepEqual(first.RouteHints, []string{"/a", "/b"}) {
		t.Errorf("RouteHints = %v, want sorted dedup [/a /b]", first.RouteHints)
	}
	for i := 0; i < 20; i++ {
		again, _ := Extract("x.go", src)
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs", i)
		}
	}
}

func TestBrokenSourceKeepsSharedFallbackWithoutPanic(t *testing.T) {
	cases := map[string][]byte{
		"pkg/Broken.java": []byte("@RestController\npublic class {{{ \"/x"),
		"app/broken.py":   []byte("@app.get(\"/x\"\ndef ("),
		"web/broken.ts":   []byte("export const = `/x${"),
	}
	for rel, src := range cases {
		got, err := Extract(rel, src)
		if err != nil {
			t.Fatalf("Extract(%s) error = %v, want tolerant result", rel, err)
		}
		if got.Role == "" {
			t.Errorf("Extract(%s) Role empty, want a valid role", rel)
		}
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
