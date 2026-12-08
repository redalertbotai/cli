package ast

import (
	"reflect"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

func TestExtractGo(t *testing.T) {
	src := []byte(`package handler

import (
	"database/sql"
	"net/http"
	"github.com/acme/app/internal/service"
)

func Helper() {}

func Handle(w http.ResponseWriter, r *http.Request) { service.Run() }

type Store struct{ db *sql.DB }
`)
	got, err := Extract("internal/handler/handle.go", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleEntrypoint {
		t.Errorf("Role = %q, want entrypoint (entrypoint outranks repository)", got.Role)
	}
	wantImports := []string{"database/sql", "github.com/acme/app/internal/service", "net/http"}
	if !reflect.DeepEqual(got.InternalImportHints, wantImports) {
		t.Errorf("imports = %v, want %v", got.InternalImportHints, wantImports)
	}
	if !reflect.DeepEqual(got.Symbols, []string{"Handle", "Helper", "Store"}) {
		t.Errorf("symbols = %v, want [Handle Helper Store]", got.Symbols)
	}
}

func TestExtractJava(t *testing.T) {
	src := []byte(`package com.example.demo.controller;

import com.example.demo.service.UserService;
import static org.junit.Assert.assertTrue;

@RestController
public class UserController {
    private void hidden() {}
    public String list() { return ""; }
}
`)
	got, err := Extract("src/main/java/com/example/demo/controller/UserController.java", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleEntrypoint {
		t.Errorf("Role = %q, want entrypoint", got.Role)
	}
	if !reflect.DeepEqual(got.Symbols, []string{"UserController", "list"}) {
		t.Errorf("symbols = %v, want [UserController list]", got.Symbols)
	}
	if len(got.InternalImportHints) != 2 {
		t.Errorf("imports = %v, want 2 entries", got.InternalImportHints)
	}
}

func TestExtractPythonRoute(t *testing.T) {
	src := []byte(`import os
from app.services import users

@app.get("/users")
def list_users():
    return users.all()

def _private():
    pass
`)
	got, err := Extract("app/routes/users.py", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleEntrypoint {
		t.Errorf("Role = %q, want entrypoint", got.Role)
	}
	if !reflect.DeepEqual(got.InternalImportHints, []string{"app.services", "os"}) {
		t.Errorf("imports = %v", got.InternalImportHints)
	}
	if !reflect.DeepEqual(got.Symbols, []string{"list_users"}) {
		t.Errorf("symbols = %v, want [list_users]", got.Symbols)
	}
}

func TestExtractTypeScriptImportsAndSymbols(t *testing.T) {
	src := []byte(`import { prisma } from "@/lib/db";
const fs = require("./util");
export function getUser() { return prisma.user.findMany(); }
export const LIMIT = 10;
`)
	got, err := Extract("src/services/user.ts", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleRepository {
		t.Errorf("Role = %q, want repository", got.Role)
	}
	if !reflect.DeepEqual(got.InternalImportHints, []string{"./util", "@/lib/db"}) {
		t.Errorf("imports = %v", got.InternalImportHints)
	}
	if !reflect.DeepEqual(got.Symbols, []string{"LIMIT", "getUser"}) {
		t.Errorf("symbols = %v", got.Symbols)
	}
}

func TestExtractTSXRoute(t *testing.T) {
	src := []byte(`import { NextResponse } from "next/server";
export async function GET() { return NextResponse.json({}); }
`)
	got, err := Extract("app/api/users/route.tsx", src)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleEntrypoint {
		t.Errorf("Role = %q, want entrypoint", got.Role)
	}
}

func TestExtractUnsupportedLanguageIsShared(t *testing.T) {
	got, err := Extract("docs/readme.md", []byte("# hi"))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got.Role != domain.RoleShared || got.InternalImportHints != nil || got.Symbols != nil {
		t.Errorf("got %+v, want shared with no facts", got)
	}
}

func TestExtractBrokenSourceIsTolerant(t *testing.T) {
	src := []byte("package x\n\nfunc Ok() {}\n\nfunc Broken( {\n")
	got, err := Extract("pkg/x.go", src)
	if err != nil {
		t.Fatalf("Extract returned error on syntax error: %v", err)
	}
	if !reflect.DeepEqual(got.Symbols, []string{"Ok"}) {
		t.Errorf("symbols = %v, want [Ok]", got.Symbols)
	}
}

func TestExtractIsDeterministic(t *testing.T) {
	src := []byte("package x\n\nimport (\n\t\"b\"\n\t\"a\"\n)\n\nfunc Z() {}\nfunc A() {}\n")
	first, _ := Extract("x.go", src)
	for i := 0; i < 20; i++ {
		again, _ := Extract("x.go", src)
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs: %+v vs %+v", i, again, first)
		}
	}
	if !reflect.DeepEqual(first.InternalImportHints, []string{"a", "b"}) || !reflect.DeepEqual(first.Symbols, []string{"A", "Z"}) {
		t.Errorf("unsorted output: %+v", first)
	}
}

func TestLoadTSAliases(t *testing.T) {
	raw := []byte(`{
	  // Next.js defaults
	  "compilerOptions": {
	    "baseUrl": ".", /* base */
	    "paths": {
	      "@/*": ["./src/*"],
	    },
	  }
	}`)
	baseURL, paths := LoadTSAliases(raw)
	if baseURL != "." {
		t.Errorf("baseURL = %q, want \".\"", baseURL)
	}
	if !reflect.DeepEqual(paths, map[string][]string{"@/*": {"./src/*"}}) {
		t.Errorf("paths = %v", paths)
	}
}

func TestLoadTSAliasesMalformedIsEmpty(t *testing.T) {
	baseURL, paths := LoadTSAliases([]byte("{not json"))
	if baseURL != "" || paths != nil {
		t.Errorf("got (%q, %v), want empty", baseURL, paths)
	}
}
