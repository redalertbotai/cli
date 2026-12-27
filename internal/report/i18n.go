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

	// Analysis coverage, SCA status and not-evaluated labels (shared by Markdown and Terminal).
	coverageNotEvaluatedTitle    string
	coverageNotEvaluatedNone     string
	coverageNotEvaluatedCount    string
	coverageScaTitle             string
	coverageScaStatus            string
	coverageScaStatusDone        string
	coverageScaStatusPartial     string
	coverageScaStatusUnavailable string
	coverageScaManifests         string
	coverageScaDependencies      string
	coverageScaExtracted         string
	coverageScaUnresolved        string
	coverageScaNotQueried        string
	coverageScaUncoveredNoteFmt  string
	coverageScaLegacyAggregate   string
	coverageDiagnosticsTitle     string
	coverageDroppedWarnFmt       string
	coverageRangeWarnFmt         string
	coverageNone                 string
	scaStatusDegradedText        string
	scaStatusDegradedUnresolved  string
	scaStatusDegradedNotQueried  string
	scaStatusDisabledText        string
	scaStatusSkippedText         string
	scaStatusUnknownText         string
	scaUncoveredFmt              string
	scaNoVulnsCoveredFmt         string
	skippedMoreFmt               string

	// Files not inspected warning (ignored or sensitive files skipped during scan).
	coverageUninspectedWarningFmt string

	// Worktree state labels (Markdown and Terminal).
	worktreeLabel         string
	worktreeFilesFmt      string
	worktreeUnknownNote   string
	terminalWorktreeLabel string

	// Scope, analyzed/context and failed/omitted coverage labels (shared by Markdown and Terminal).
	coverageInScope                   string
	coverageAnalyzed                  string
	coverageContextFiles              string
	coverageFailedTitle               string
	coverageContextOmitTitle          string
	coverageFailedCount               string
	coverageContextOmitCount          string
	coverageContextOmittedIncludedFmt string
	coverageContextOmittedOnlyFmt     string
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
	markdownSCAHeader:    "| Manifest | Package | Current Version | Fixed Version | CVE | Severity | Ecosystem |",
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

	coverageNotEvaluatedTitle:         "Not evaluated (infrastructure and config not sent)",
	coverageNotEvaluatedNone:          "No infrastructure or configuration files were left unevaluated.",
	coverageNotEvaluatedCount:         "Not evaluated",
	coverageScaTitle:                  "Software composition analysis (SCA)",
	coverageScaStatus:                 "SCA status",
	coverageScaStatusDone:             "Completed",
	coverageScaStatusPartial:          "Partial",
	coverageScaStatusUnavailable:      "Unavailable",
	coverageScaManifests:              "SCA manifests",
	coverageScaDependencies:           "Dependencies verified",
	coverageScaExtracted:              "Dependencies extracted",
	coverageScaUnresolved:             "Unresolved dependencies",
	coverageScaNotQueried:             "Not queried dependencies",
	coverageScaUncoveredNoteFmt:       "The following ecosystems detected in the repository do not yet have automatic advisory scanning: %s.",
	coverageScaLegacyAggregate:        "This scan aggregated SCA counters per batch; per-manifest counts are unavailable because the server did not return a manifest breakdown.",
	coverageDiagnosticsTitle:          "Diagnostics",
	coverageDroppedWarnFmt:            "Warning: %d candidate(s) were dropped during analysis.",
	coverageRangeWarnFmt:              "Warning: %d line range(s) were adjusted during analysis.",
	coverageNone:                      "none",
	scaStatusDegradedText:             "SCA did not complete the evaluation (status: %s). Dependency results may be incomplete.",
	scaStatusDegradedUnresolved:       "%d dependencies could not be resolved and were not queried",
	scaStatusDegradedNotQueried:       "%d dependencies were not queried",
	scaStatusDisabledText:             "SCA did not complete the evaluation (status: %s). No conclusion is drawn about dependencies.",
	scaStatusSkippedText:              "SCA did not complete the evaluation (status: %s). No conclusion is drawn about dependencies.",
	scaStatusUnknownText:              "SCA coverage was not reported for this scan; no conclusion is drawn about dependencies.",
	scaUncoveredFmt:                   "SCA did not evaluate %s; there is no conclusion for those ecosystems.",
	scaNoVulnsCoveredFmt:              "No known vulnerabilities were found for the covered manifests (%s).",
	skippedMoreFmt:                    "... and %d more",
	coverageUninspectedWarningFmt:     "Ignored or sensitive files were not inspected and may contain secrets; no content is read.",
	worktreeLabel:                     "Worktree",
	worktreeFilesFmt:                  "%d files",
	worktreeUnknownNote:               "the working tree state could not be determined",
	terminalWorktreeLabel:             "Worktree",
	coverageInScope:                   "Files in scope",
	coverageAnalyzed:                  "Files analyzed",
	coverageContextFiles:              "Context files",
	coverageFailedTitle:               "Files not evaluated (batch failed)",
	coverageContextOmitTitle:          "Context omitted from specific batches (budget)",
	coverageFailedCount:               "Files not evaluated",
	coverageContextOmitCount:          "Context files with batch omissions",
	coverageContextOmittedIncludedFmt: "omitted in batches %s; included in batches %s",
	coverageContextOmittedOnlyFmt:     "omitted in batches %s; not included in any batch",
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
	markdownSCAHeader:    "| Manifesto | Pacote | Versão Atual | Versão Corrigida | CVE | Severidade | Ecossistema |",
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

	coverageNotEvaluatedTitle:         "Não avaliados (infraestrutura e config não enviados)",
	coverageNotEvaluatedNone:          "Nenhum arquivo de infraestrutura ou configuração ficou sem avaliação.",
	coverageNotEvaluatedCount:         "Não avaliados",
	coverageScaTitle:                  "Análise de composição de software (SCA)",
	coverageScaStatus:                 "Status do SCA",
	coverageScaStatusDone:             "Concluído",
	coverageScaStatusPartial:          "Parcial",
	coverageScaStatusUnavailable:      "Indisponível",
	coverageScaManifests:              "Manifestos SCA",
	coverageScaDependencies:           "Dependências verificadas",
	coverageScaExtracted:              "Dependências extraídas",
	coverageScaUnresolved:             "Dependências não resolvidas",
	coverageScaNotQueried:             "Dependências não consultadas",
	coverageScaUncoveredNoteFmt:       "Os seguintes ecossistemas detectados no repositório ainda não possuem varredura automática de advisories: %s.",
	coverageScaLegacyAggregate:        "Esta análise agregou os contadores do SCA por lote; as contagens por manifesto não estão disponíveis porque o servidor não retornou o detalhamento por manifesto.",
	coverageDiagnosticsTitle:          "Diagnósticos",
	coverageDroppedWarnFmt:            "Aviso: %d candidato(s) foram descartados durante a análise.",
	coverageRangeWarnFmt:              "Aviso: %d intervalo(s) de linhas foram ajustados durante a análise.",
	coverageNone:                      "nenhum",
	scaStatusDegradedText:             "O SCA não concluiu a avaliação (status: %s). Os resultados de dependências podem estar incompletos.",
	scaStatusDegradedUnresolved:       "%d dependências não puderam ser resolvidas e não foram consultadas",
	scaStatusDegradedNotQueried:       "%d dependências não foram consultadas",
	scaStatusDisabledText:             "O SCA não concluiu a avaliação (status: %s). Nenhuma conclusão é feita sobre as dependências.",
	scaStatusSkippedText:              "O SCA não concluiu a avaliação (status: %s). Nenhuma conclusão é feita sobre as dependências.",
	scaStatusUnknownText:              "A cobertura do SCA não foi informada nesta análise; nenhuma conclusão é feita sobre as dependências.",
	scaUncoveredFmt:                   "O SCA não avaliou %s; não há conclusão para esses ecossistemas.",
	scaNoVulnsCoveredFmt:              "Nenhuma vulnerabilidade conhecida foi encontrada nos manifestos cobertos (%s).",
	skippedMoreFmt:                    "... e mais %d",
	coverageUninspectedWarningFmt:     "Arquivos ignorados ou sensíveis não foram inspecionados e podem conter segredos; nenhum conteúdo é lido.",
	worktreeLabel:                     "Worktree",
	worktreeFilesFmt:                  "%d arquivos",
	worktreeUnknownNote:               "não foi possível determinar o estado do worktree",
	terminalWorktreeLabel:             "Worktree",
	coverageInScope:                   "Arquivos no escopo",
	coverageAnalyzed:                  "Arquivos analisados",
	coverageContextFiles:              "Arquivos de contexto",
	coverageFailedTitle:               "Arquivos não avaliados (falha de lote)",
	coverageContextOmitTitle:          "Contexto não incluído em lotes específicos (orçamento)",
	coverageFailedCount:               "Arquivos não avaliados",
	coverageContextOmitCount:          "Arquivos de contexto com omissão em lotes",
	coverageContextOmittedIncludedFmt: "omitido em lotes %s; incluído em lotes %s",
	coverageContextOmittedOnlyFmt:     "omitido em lotes %s; não incluído em nenhum lote",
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
