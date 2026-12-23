package service

import "regexp"

// botMemorySecretPatterns matches common credential/secret shapes that must
// never be persisted in a Bot memory. The write path rejects matches with
// ErrBotMemorySensitive; the retrieval path defensively skips them too.
var botMemorySecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{12,}=*`),
	regexp.MustCompile(`(?i)\b(?:password|passwd|pwd|secret|api[_-]?key|apikey|access[_-]?key|client[_-]?secret|auth[_-]?token|refresh[_-]?token|private[_-]?key)\b\s*[:=]\s*["']?[^\s"',;]{4,}`),
	regexp.MustCompile(`(?i)["'][A-Za-z0-9_-]*(?:password|secret|token|api[_-]?key)[A-Za-z0-9_-]*["']\s*:\s*["'][^"']{3,}["']`),
	regexp.MustCompile(`(?i)\bexport\s+[A-Z0-9_]*(?:TOKEN|SECRET|KEY|PASSWORD)=`),
	regexp.MustCompile(`(?i)[?&](?:token|key|api[_-]?key|access[_-]?token)=[^\s&]{6,}`),
}

// containsSensitiveMemoryValue reports whether s looks like it embeds a secret
// value (API key, token, private key, password assignment, bearer header, ...).
func containsSensitiveMemoryValue(s string) bool {
	if s == "" {
		return false
	}
	for _, re := range botMemorySecretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}
