package ast

import (
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// TestPathRoleAcceptanceTable pins the Tech Spec §5.2 precedence: repository, service,
// transversal control tokens, entrypoint, config, shared. The Java base package
// "com/redcodealert/api/" must never promote a file to entrypoint on its own.
func TestPathRoleAcceptanceTable(t *testing.T) {
	cases := []struct {
		rel  string
		want domain.FileRole
	}{
		{"src/main/java/com/redcodealert/api/core/service/FooService.java", domain.RoleService},
		{"src/main/java/com/redcodealert/api/core/domain/Foo.java", domain.RoleShared},
		{"src/main/java/com/redcodealert/api/entrypoint/backoffice/BackofficeMcpConfigController.java", domain.RoleEntrypoint},
		{"src/main/java/com/redcodealert/api/entrypoint/filter/BackofficeAccessFilter.java", domain.RoleService},
		{"app/api/users/route.tsx", domain.RoleEntrypoint},
		{"cmd/redalert/main.go", domain.RoleEntrypoint},
		{"src/main/java/com/redcodealert/api/config/McpHotConfigResponseDto.java", domain.RoleConfig},
		{"src/main/java/com/redcodealert/api/core/repository/UserRepository.java", domain.RoleRepository},
	}
	for _, tc := range cases {
		if got := pathRole(tc.rel); got != tc.want {
			t.Errorf("pathRole(%q) = %q, want %q", tc.rel, got, tc.want)
		}
	}
}

func TestPathRoleControlTokensAcrossSeparatorsAndCamelCase(t *testing.T) {
	cases := map[string]domain.FileRole{
		"web/foo_filter.ts":               domain.RoleService,
		"src/authenticationfilter.java":   domain.RoleService,
		"app/middleware/logger.js":        domain.RoleService,
		"pkg/AuthGuard.ts":                domain.RoleService,
		"pkg/rate-limit-interceptor.go":   domain.RoleService,
		"pkg/GlobalControllerAdvice.java": domain.RoleService,
		"pkg/errorhandler.go":             domain.RoleService,
		"pkg/RestExceptionHandler.java":   domain.RoleService,
		"pkg/input.sanitizer.ts":          domain.RoleService,
		"pkg/RequestValidator.java":       domain.RoleService,
	}
	for rel, want := range cases {
		if got := pathRole(rel); got != want {
			t.Errorf("pathRole(%q) = %q, want %q", rel, got, want)
		}
	}
}

func TestPathRoleGenericHandlerControllerRouteAreNotControlTokens(t *testing.T) {
	// "handler", "controller" and "route" alone are entrypoint hints, never control tokens.
	for _, rel := range []string{"internal/handler/handle.go", "src/controller/UserController.java", "app/route/page.ts"} {
		if got := pathRole(rel); got != domain.RoleEntrypoint {
			t.Errorf("pathRole(%q) = %q, want entrypoint", rel, got)
		}
	}
}

func TestPathRoleServiceBeatsControlTokenRepositoryBeatsAll(t *testing.T) {
	if got := pathRole("core/service/AuthFilter.java"); got != domain.RoleService {
		t.Errorf("service+filter = %q, want service", got)
	}
	if got := pathRole("core/repository/AuditFilter.java"); got != domain.RoleRepository {
		t.Errorf("repository+filter = %q, want repository", got)
	}
}

func TestPathRoleDoesNotMatchApiSegment(t *testing.T) {
	if got := pathRole("src/main/java/com/redcodealert/api/core/Plain.java"); got == domain.RoleEntrypoint {
		t.Errorf("pathRole with base api package = %q, must not be entrypoint", got)
	}
}

func TestPathTokensSplitsSeparatorsAndCamelCase(t *testing.T) {
	got := pathTokens("com/redcodealert/McpHotConfig_v2.java")
	want := []string{"com", "redcodealert", "mcp", "hot", "config", "v2", "java"}
	if len(got) != len(want) {
		t.Fatalf("pathTokens = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pathTokens = %v, want %v", got, want)
		}
	}
}
