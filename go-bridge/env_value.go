package main

import (
	"fmt"
	"strings"
)

// Settings files hold KEY="value" lines. A shell reads the init script and
// secrets.env, systemd reads them as EnvironmentFile=. Inside double quotes
// only these four characters are special, and both undo the same escapes.
var (
	envValueEscaper   = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")
	envValueUnescaper = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, "$", "\\`", "`")
)

// quoteEnvValue encodes v for such a line. Blanks around it come from pasting
// and are dropped.
func quoteEnvValue(v string) string {
	return `"` + envValueEscaper.Replace(strings.TrimSpace(v)) + `"`
}

// unquoteEnvValue reads the value of such a line. Lines written by hand may
// have single quotes or none.
func unquoteEnvValue(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return envValueUnescaper.Replace(s[1 : len(s)-1])
	}
	return strings.Trim(s, `"'`)
}

// checkEnvValues names a setting that would not come back unchanged after the
// restart: the files are read line by line, and a blank around a password,
// unlike one around a pasted token, is part of it.
func checkEnvValues(updates map[string]string) error {
	for key, v := range updates {
		trimmed := strings.TrimSpace(v)
		if strings.ContainsAny(trimmed, "\r\n\x00") {
			return fmt.Errorf("%s contains a line break and cannot be saved", key)
		}
		if trimmed != v && strings.HasSuffix(key, "_PASSWORD") {
			return fmt.Errorf("%s starts or ends with a blank and cannot be saved", key)
		}
	}
	return nil
}
