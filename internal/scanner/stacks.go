package scanner

import (
	"bytes"
	"sort"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// Stack identifiers reported in domain.ScanResult.Stacks.
const (
	stackJavaSpring    domain.Stack = "java-spring"
	stackNodeNextJS    domain.Stack = "node-nextjs"
	stackNodeExpress   domain.Stack = "node-express"
	stackTypeScript    domain.Stack = "typescript"
	stackJavaScript    domain.Stack = "javascript"
	stackPythonFastAPI domain.Stack = "python-fastapi"
	stackPythonDjango  domain.Stack = "python-django"
	stackPython        domain.Stack = "python"
	stackGo            domain.Stack = "go"
)

// DetectStacks infers technology stacks from the already collected source
// files and manifests. It reads only the content held in memory, performs no
// I/O, and returns a sorted, de-duplicated list.
func DetectStacks(files []domain.SourceFile, manifests []domain.ManifestFile) []domain.Stack {
	found := make(map[domain.Stack]struct{})
	add := func(s domain.Stack) { found[s] = struct{}{} }

	for _, m := range manifests {
		switch m.Ecosystem {
		case EcosystemGo:
			add(stackGo)
		case EcosystemMaven, EcosystemGradle:
			if bytes.Contains(m.Content, []byte("spring-boot")) || bytes.Contains(m.Content, []byte("org.springframework")) {
				add(stackJavaSpring)
			}
		case EcosystemNPM:
			if bytes.Contains(m.Content, []byte(`"next"`)) {
				add(stackNodeNextJS)
			}
			if bytes.Contains(m.Content, []byte(`"express"`)) {
				add(stackNodeExpress)
			}
		case EcosystemPyPI:
			if bytes.Contains(m.Content, []byte("fastapi")) {
				add(stackPythonFastAPI)
			}
			if bytes.Contains(m.Content, []byte("django")) {
				add(stackPythonDjango)
			}
			add(stackPython)
		}
	}
	for _, f := range files {
		switch f.Language {
		case "go":
			add(stackGo)
		case "python":
			add(stackPython)
		case "typescript":
			add(stackTypeScript)
		case "javascript":
			add(stackJavaScript)
		}
	}

	stacks := make([]domain.Stack, 0, len(found))
	for s := range found {
		stacks = append(stacks, s)
	}
	sort.Slice(stacks, func(i, j int) bool { return stacks[i] < stacks[j] })
	return stacks
}
