package report

import "github.com/redalertbotai/cli/internal/domain"

// reportCatalog holds every user-facing label used by the Markdown and
// Terminal renderers. Keeping it separate from layout code makes adding a
// language a matter of filling one struct.
type reportCatalog struct {
	// Shared posture and placeholder messages.
	postureNoFindings      string
	postureCritical        string
	postureHigh            string
	postureMedium          string
	postureLow             string
	postureUnknown         string
	postureIncompleteFmt   string
	noFile                 string
	noFixAvailable         string
	terminalNoFix          string
	notProvided            string
	untitledFinding        string
	batchCompletedFmt      string
	batchZeroFailedFmt     string
	batchFailedNoCodeFmt   string
	batchFailedCodesFmt    string
	terminalCoverageWidth  int
	markdownSeverityHeader string
	markdownCountHeader    string
	markdownTotalLabel     string
	markdownHighestLabel   string
	markdownPostureLabel   string

	// Terminal renderer labels.
	terminalTitle        string
	terminalTarget       string
	terminalBranch       string
	terminalCommit       string
	terminalStacks       string
	terminalNoneDetected string
	terminalDuration     string
	terminalSummary      string
	terminalTotal        string
	terminalHighest      string
	terminalDeps         string
	terminalNoDeps       string
	terminalFindings     string
	terminalNoFindings   string
	terminalLocation     string
	terminalOccurrences  string
	terminalAnalysis     string
	terminalImpact       string
	terminalRemediation  string
	terminalCoverage     string
	terminalFiles        string
	terminalManifests    string
	terminalBatches      string
	terminalSkipped      string
	terminalFailures     string
	terminalBatchPrefix  string

	// Markdown renderer labels.
	markdownTitle        string
	markdownDate         string
	markdownScope        string
	markdownBranch       string
	markdownCommitSHA    string
	markdownStacks       string
	markdownNoneDetected string
	markdownGenerator    string
	markdownSummary      string
	markdownSCA          string
	markdownNoDeps       string
	markdownSCAHeader    string
	markdownFindings     string
	markdownNoFindings   string
	markdownLocation     string
	markdownOccurrences  string
	markdownAnalysis     string
	markdownImpact       string
	markdownRemediation  string
	markdownCoverage     string
	markdownFiles        string
	markdownManifests    string
	markdownBatches      string
	markdownSkipped      string
	markdownSkippedTitle string
	markdownNoSkipped    string
	markdownFailures     string
	markdownBatchPrefix  string
}

var englishCatalog = reportCatalog{
	postureNoFindings:    "No dependency vulnerabilities or code findings were identified in this scan.",
	postureCritical:      "Critical risk. Immediate remediation is required before release.",
	postureHigh:          "High risk. Remediation should be prioritized.",
	postureMedium:        "Medium risk. Remediation is recommended.",
	postureLow:           "Low risk. Minor hardening is recommended.",
	postureUnknown:       "Findings were reported without a severity ranking.",
	postureIncompleteFmt: " The analysis is incomplete: %d batch(es) failed.",
	noFile:               "(no file)",
	noFixAvailable:       "No fix available",
	terminalNoFix:        "no fix available",
	notProvided:          "_Not provided._",
	untitledFinding:      "(untitled finding)",
	batchCompletedFmt:    "%d/%d completed",
	batchZeroFailedFmt:   "%s, 0 failed",
	batchFailedNoCodeFmt: "%s (%d failed)",
	batchFailedCodesFmt:  "%s (%d failed: %s)",

	markdownSeverityHeader: "Severity",
	markdownCountHeader:    "Count",
	markdownTotalLabel:     "TOTAL",
	markdownHighestLabel:   "Highest severity",
	markdownPostureLabel:   "Overall posture",

	terminalTitle:         "Red Alert Bot — Security Audit",
	terminalTarget:        "Target",
	terminalBranch:        "Branch",
	terminalCommit:        "Commit",
	terminalStacks:        "Stacks",
	terminalNoneDetected:  "none detected",
	terminalDuration:      "Duration",
	terminalSummary:       "Severity Summary",
	terminalTotal:         "TOTAL",
	terminalHighest:       "Highest severity",
	terminalDeps:          "Dependency Vulnerabilities (SCA)",
	terminalNoDeps:        "  No dependency vulnerabilities found.",
	terminalFindings:      "Code & Architecture Findings",
	terminalNoFindings:    "  No code or architecture findings.",
	terminalLocation:      "Location",
	terminalOccurrences:   "Occurrences",
	terminalAnalysis:      "Analysis",
	terminalImpact:        "Impact",
	terminalRemediation:   "Remediation",
	terminalCoverage:      "Scan Coverage",
	terminalFiles:         "Files scanned:",
	terminalManifests:     "Manifests scanned:",
	terminalBatches:       "Batches:",
	terminalSkipped:       "Skipped files:",
	terminalFailures:      "Batch failures:",
	terminalBatchPrefix:   "batch",
	terminalCoverageWidth: 19,

	markdownTitle:        "# Red Alert Bot — Security Audit Report",
	markdownDate:         "Date (UTC)",
	markdownScope:        "Scope",
	markdownBranch:       "Branch",
	markdownCommitSHA:    "Commit SHA",
	markdownStacks:       "Stacks",
	markdownNoneDetected: "none detected",
	markdownGenerator:    "Generator",
	markdownSummary:      "Executive Summary",
	markdownSCA:          "Dependency Vulnerabilities (SCA)",
	markdownNoDeps:       "No dependency vulnerabilities (SCA) were found in the scanned manifests.",
	markdownSCAHeader:    "| Manifest | Package | Current Version | Fixed Version | CVE | Severity |",
	markdownFindings:     "Code & Architecture Findings",
	markdownNoFindings:   "No code or architecture findings were identified.",
	markdownLocation:     "Location",
	markdownOccurrences:  "Occurrences",
	markdownAnalysis:     "Technical Analysis & Exploitation Vector",
	markdownImpact:       "Real-World Impact",
	markdownRemediation:  "Suggested Remediation",
	markdownCoverage:     "Scan Coverage & Skipped Files",
	markdownFiles:        "Files scanned",
	markdownManifests:    "Manifests scanned",
	markdownBatches:      "Batches",
	markdownSkipped:      "Skipped files",
	markdownSkippedTitle: "Skipped Files",
	markdownNoSkipped:    "No files were skipped.",
	markdownFailures:     "Batch Failures",
	markdownBatchPrefix:  "Batch",
}

var ptBRCatalog = reportCatalog{
	postureNoFindings:    "Nenhuma vulnerabilidade de dependência ou achado de código foi identificado nesta análise.",
	postureCritical:      "Risco crítico. A remediação imediata é necessária antes do release.",
	postureHigh:          "Risco alto. A remediação deve ser priorizada.",
	postureMedium:        "Risco médio. A remediação é recomendada.",
	postureLow:           "Risco baixo. Ajustes menores de segurança são recomendados.",
	postureUnknown:       "Foram reportados achados sem classificação de severidade.",
	postureIncompleteFmt: " A análise está incompleta: %d lote(s) falharam.",
	noFile:               "(sem arquivo)",
	noFixAvailable:       "Sem correção disponível",
	terminalNoFix:        "sem correção disponível",
	notProvided:          "_Não informado._",
	untitledFinding:      "(achado sem título)",
	batchCompletedFmt:    "%d/%d concluídos",
	batchZeroFailedFmt:   "%s, 0 com falha",
	batchFailedNoCodeFmt: "%s (%d com falha)",
	batchFailedCodesFmt:  "%s (%d com falha: %s)",

	markdownSeverityHeader: "Severidade",
	markdownCountHeader:    "Quantidade",
	markdownTotalLabel:     "TOTAL",
	markdownHighestLabel:   "Maior severidade",
	markdownPostureLabel:   "Postura geral",

	terminalTitle:         "Red Alert Bot — Auditoria de Segurança",
	terminalTarget:        "Alvo",
	terminalBranch:        "Ramo",
	terminalCommit:        "Commit",
	terminalStacks:        "Stacks",
	terminalNoneDetected:  "nenhuma detectada",
	terminalDuration:      "Duração",
	terminalSummary:       "Resumo de Severidade",
	terminalTotal:         "TOTAL",
	terminalHighest:       "Maior severidade",
	terminalDeps:          "Vulnerabilidades de Dependências (SCA)",
	terminalNoDeps:        "  Nenhuma vulnerabilidade de dependências encontrada.",
	terminalFindings:      "Achados de Código e Arquitetura",
	terminalNoFindings:    "  Nenhum achado de código ou arquitetura.",
	terminalLocation:      "Local",
	terminalOccurrences:   "Ocorrências",
	terminalAnalysis:      "Análise",
	terminalImpact:        "Impacto",
	terminalRemediation:   "Remediação",
	terminalCoverage:      "Cobertura da Análise",
	terminalFiles:         "Arquivos analisados:",
	terminalManifests:     "Manifestos analisados:",
	terminalBatches:       "Lotes:",
	terminalSkipped:       "Arquivos ignorados:",
	terminalFailures:      "Falhas de lotes:",
	terminalBatchPrefix:   "lote",
	terminalCoverageWidth: 23,

	markdownTitle:        "# Red Alert Bot — Relatório de Auditoria de Segurança",
	markdownDate:         "Data (UTC)",
	markdownScope:        "Escopo",
	markdownBranch:       "Ramo",
	markdownCommitSHA:    "Commit SHA",
	markdownStacks:       "Stacks",
	markdownNoneDetected: "nenhuma detectada",
	markdownGenerator:    "Gerador",
	markdownSummary:      "Resumo Executivo",
	markdownSCA:          "Vulnerabilidades de Dependências (SCA)",
	markdownNoDeps:       "Nenhuma vulnerabilidade de dependência (SCA) foi encontrada nos manifestos analisados.",
	markdownSCAHeader:    "| Manifesto | Pacote | Versão Atual | Versão Corrigida | CVE | Severidade |",
	markdownFindings:     "Achados de Código e Arquitetura",
	markdownNoFindings:   "Nenhum achado de código ou arquitetura foi identificado.",
	markdownLocation:     "Local",
	markdownOccurrences:  "Ocorrências",
	markdownAnalysis:     "Análise Técnica e Vetor de Exploração",
	markdownImpact:       "Impacto no Mundo Real",
	markdownRemediation:  "Remediação Sugerida",
	markdownCoverage:     "Cobertura da Análise e Arquivos Ignorados",
	markdownFiles:        "Arquivos analisados",
	markdownManifests:    "Manifestos analisados",
	markdownBatches:      "Lotes",
	markdownSkipped:      "Arquivos ignorados",
	markdownSkippedTitle: "Arquivos Ignorados",
	markdownNoSkipped:    "Nenhum arquivo foi ignorado.",
	markdownFailures:     "Falhas de Lotes",
	markdownBatchPrefix:  "Lote",
}

func catalogFor(lang string) *reportCatalog {
	if lang == "" {
		return &englishCatalog
	}
	normalized, err := domain.NormalizeLanguage(lang)
	if err != nil {
		return &englishCatalog
	}
	if normalized == domain.LanguagePortugueseBrazil {
		return &ptBRCatalog
	}
	return &englishCatalog
}
