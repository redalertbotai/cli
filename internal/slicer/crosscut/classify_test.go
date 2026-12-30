package crosscut

import (
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

func TestClassifyPositivesMultiStack(t *testing.T) {
	tests := []struct {
		name     string
		rel      string
		language string
		meta     domain.FileMetadata
		want     domain.ContextKind
	}{
		{
			name:     "go middleware with net/http import",
			rel:      "internal/http/auth_middleware.go",
			language: "go",
			meta:     domain.FileMetadata{Role: domain.RoleShared, InternalImportHints: []string{"net/http"}},
			want:     domain.ContextKindGlobalControl,
		},
		{
			name:     "go trace filter by name without route",
			rel:      "internal/http/trace_filter.go",
			language: "go",
			meta:     domain.FileMetadata{Role: domain.RoleShared, InternalImportHints: []string{"net/http"}},
			want:     domain.ContextKindGlobalControl,
		},
		{
			name:     "java spring OncePerRequestFilter symbol",
			rel:      "src/main/java/com/acme/api/entrypoint/filter/TraceIdFilter.java",
			language: "java",
			meta: domain.FileMetadata{
				Role:    domain.RoleEntrypoint,
				Symbols: []string{"TraceIdFilter", "OncePerRequestFilter"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "java servlet Filter with jakarta import",
			rel:      "src/main/java/com/acme/web/SessionFilter.java",
			language: "java",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				Symbols:             []string{"Filter"},
				InternalImportHints: []string{"jakarta.servlet.Filter"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "java OncePerRequestFilter import without filter name or symbols",
			rel:      "src/main/java/com/acme/web/RequestLogger.java",
			language: "java",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"org.springframework.web.filter.OncePerRequestFilter"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "java HandlerInterceptor import",
			rel:      "src/main/java/com/acme/web/RequestTiming.java",
			language: "java",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"org.springframework.web.servlet.HandlerInterceptor"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "java servlet HttpFilter import",
			rel:      "src/main/java/com/acme/web/RequestWrapper.java",
			language: "java",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"jakarta.servlet.http.HttpFilter"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "go chi router middleware with control name",
			rel:      "internal/http/auth_middleware.go",
			language: "go",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"github.com/go-chi/chi/v5"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "java ControllerAdvice annotation",
			rel:      "src/main/java/com/acme/web/ApiExceptionAdvice.java",
			language: "java",
			meta: domain.FileMetadata{
				Role:        domain.RoleShared,
				Annotations: []string{"RestControllerAdvice"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "node express middleware import with middleware name",
			rel:      "src/middleware/auth.ts",
			language: "typescript",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"express"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "node nest guard decorator annotation",
			rel:      "src/common/roles.guard.ts",
			language: "typescript",
			meta: domain.FileMetadata{
				Role:        domain.RoleShared,
				Annotations: []string{"UseGuards"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "python fastapi middleware import",
			rel:      "app/middleware/request_id.py",
			language: "python",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"fastapi"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "python fastapi dependency with auth token",
			rel:      "app/deps/authentication.py",
			language: "python",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"fastapi.security"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "python exception handler decorator",
			rel:      "app/errors.py",
			language: "python",
			meta: domain.FileMetadata{
				Role:        domain.RoleShared,
				Annotations: []string{"exception_handler"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "python fastapi middleware decorator on main",
			rel:      "app/main.py",
			language: "python",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"fastapi"},
				Annotations:         []string{"app.middleware"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "python fastapi dotted exception handler decorator",
			rel:      "app/main.py",
			language: "python",
			meta: domain.FileMetadata{
				Role:                domain.RoleShared,
				InternalImportHints: []string{"fastapi"},
				Annotations:         []string{"app.exception_handler"},
			},
			want: domain.ContextKindGlobalControl,
		},
		{
			name:     "unknown stack classified only by path name",
			rel:      "lib/rate_limit_guard.rs",
			language: "rust",
			meta:     domain.FileMetadata{Role: domain.RoleShared},
			want:     domain.ContextKindGlobalControl,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.rel, tc.language, tc.meta); got != tc.want {
				t.Fatalf("Classify(%q) = %q, want %q", tc.rel, got, tc.want)
			}
		})
	}
}

func TestClassifyNegatives(t *testing.T) {
	tests := []struct {
		name     string
		rel      string
		language string
		meta     domain.FileMetadata
	}{
		{
			name:     "user controller entrypoint is not a control",
			rel:      "src/main/java/com/acme/api/entrypoint/UserController.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint, Symbols: []string{"UserController"}},
		},
		{
			name:     "user service is not a control",
			rel:      "src/main/java/com/acme/core/service/UserService.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleService, Symbols: []string{"UserService"}},
		},
		{
			name:     "user validator on entrypoint is not a control",
			rel:      "src/main/java/com/acme/entrypoint/UserValidator.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint},
		},
		{
			name:     "dto model is not a control",
			rel:      "src/main/java/com/acme/core/domain/UserDto.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleShared},
		},
		{
			name:     "plain go file is not a control",
			rel:      "internal/foo/foo.go",
			language: "go",
			meta:     domain.FileMetadata{Role: domain.RoleShared, InternalImportHints: []string{"fmt"}},
		},
		{
			name:     "go handler alone is not a control",
			rel:      "internal/http/user_handler.go",
			language: "go",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint, InternalImportHints: []string{"net/http"}},
		},
		{
			name:     "auth controller entrypoint is not a control",
			rel:      "src/main/java/com/acme/entrypoint/AuthController.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint},
		},
		{
			name:     "security controller entrypoint is not a control",
			rel:      "src/main/java/com/acme/entrypoint/SecurityController.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint},
		},
		{
			name:     "policy controller entrypoint is not a control",
			rel:      "src/main/java/com/acme/entrypoint/PolicyController.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint},
		},
		{
			name:     "java filter test is never context",
			rel:      "src/test/java/com/acme/entrypoint/filter/BackofficeAccessFilterTest.java",
			language: "java",
			meta:     domain.FileMetadata{Role: domain.RoleService},
		},
		{
			name:     "express route file without control token is not a control",
			rel:      "src/routes/users.ts",
			language: "typescript",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint, InternalImportHints: []string{"express"}},
		},
		{
			name:     "python route decorator alone is not a control",
			rel:      "app/main.py",
			language: "python",
			meta:     domain.FileMetadata{Role: domain.RoleEntrypoint, InternalImportHints: []string{"fastapi"}, Annotations: []string{"app.get"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.rel, tc.language, tc.meta); got != domain.ContextKindNone {
				t.Fatalf("Classify(%q) = %q, want none", tc.rel, got)
			}
		})
	}
}

func TestClassifyAuthOnlyOutsideEntrypoint(t *testing.T) {
	auth := domain.FileMetadata{Role: domain.RoleService}
	if got := Classify("src/security/AuthHelper.java", "java", auth); got != domain.ContextKindGlobalControl {
		t.Fatalf("auth helper outside entrypoint = %q, want global_control", got)
	}
	entry := domain.FileMetadata{Role: domain.RoleEntrypoint}
	if got := Classify("src/entrypoint/AuthController.java", "java", entry); got != domain.ContextKindNone {
		t.Fatalf("auth controller on entrypoint = %q, want none", got)
	}
}

func TestClassifyExcludesTestsAndFixtures(t *testing.T) {
	meta := domain.FileMetadata{
		Role:        domain.RoleShared,
		Annotations: []string{"ControllerAdvice"},
		RouteHints:  []string{"/v1"},
	}
	for _, rel := range []string{
		"src/middleware/auth_test.go",
		"src/middleware/auth.test.ts",
		"src/middleware/auth.spec.ts",
		"testdata/middleware/auth.go",
		"internal/testdata/guard/fixture.go",
	} {
		if got := Classify(rel, "go", meta); got != domain.ContextKindNone {
			t.Errorf("Classify(%q) = %q, want none", rel, got)
		}
	}
}

func TestClassifyRouteVersusGlobal(t *testing.T) {
	route := domain.FileMetadata{
		Role:       domain.RoleShared,
		RouteHints: []string{"/v1/backoffice"},
	}
	if got := Classify("src/main/java/com/acme/entrypoint/filter/BackofficeAccessFilter.java", "java", route); got != domain.ContextKindRouteControl {
		t.Fatalf("BackofficeAccessFilter with route = %q, want route_control", got)
	}

	global := domain.FileMetadata{Role: domain.RoleShared}
	if got := Classify("src/main/java/com/acme/entrypoint/filter/TraceIdFilter.java", "java", global); got != domain.ContextKindGlobalControl {
		t.Fatalf("TraceIdFilter without route = %q, want global_control", got)
	}
}

func TestClassifyUnknownStackPathFallback(t *testing.T) {
	meta := domain.FileMetadata{Role: domain.RoleShared}
	if got := Classify("core/sanitizer_utils.xyz", "", meta); got != domain.ContextKindGlobalControl {
		t.Fatalf("sanitizer by path with unknown stack = %q, want global_control", got)
	}
	if got := Classify("core/plain_util.xyz", "", meta); got != domain.ContextKindNone {
		t.Fatalf("plain util with unknown stack = %q, want none", got)
	}
}

func TestClassifyDeterministic(t *testing.T) {
	meta := domain.FileMetadata{
		Role:                domain.RoleShared,
		Annotations:         []string{"ControllerAdvice", "ExceptionHandler"},
		InternalImportHints: []string{"net/http", "fmt"},
		RouteHints:          []string{"/v1/a", "/v1/b"},
	}
	first := Classify("internal/http/trace_middleware.go", "go", meta)
	for i := 0; i < 50; i++ {
		if got := Classify("internal/http/trace_middleware.go", "go", meta); got != first {
			t.Fatalf("run %d = %q, want %q", i, got, first)
		}
	}
	reordered := meta
	reordered.InternalImportHints = []string{"fmt", "net/http"}
	if got := Classify("internal/http/trace_middleware.go", "go", reordered); got != first {
		t.Fatalf("reordered imports = %q, want %q", got, first)
	}
}

func TestClassifyTransversalConfigAndGuards(t *testing.T) {
	meta := domain.FileMetadata{Role: domain.RoleShared}
	positives := []struct {
		rel      string
		language string
	}{
		{"src/lib/server/shared/env/index.ts", "typescript"},
		{"src/lib/server/account/guards.ts", "typescript"},
		{"src/lib/server/admin/guards.ts", "typescript"},
	}
	for _, tc := range positives {
		if got := Classify(tc.rel, tc.language, meta); got != domain.ContextKindGlobalControl {
			t.Errorf("Classify(%q) = %q, want global_control", tc.rel, got)
		}
	}

	negatives := []struct {
		rel      string
		language string
	}{
		{"src/lib/server/shared/env/index.test.ts", "typescript"},
		{"src/lib/hooks/useAuth.ts", "typescript"},
		{"src/components/hooks/useThing.ts", "typescript"},
		{"src/hooks.client.ts", "typescript"},
		{"src/hooks.server.ts", "typescript"},
	}
	for _, tc := range negatives {
		if got := Classify(tc.rel, tc.language, meta); got != domain.ContextKindNone {
			t.Errorf("Classify(%q) = %q, want none", tc.rel, got)
		}
	}
}
