package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// `claude plugin install` installs from the catalog and then refreshes the
// marketplace; a refresh failure exits non-zero even though the plugin is
// installed. That must not surface as "install failed".
func TestInstallOne_MarketplaceRefreshWarningStillCountsAsInstalled(t *testing.T) {
	cli := writeFakeCLIExit(t,
		`echo Successfully installed plugin: document-skills@anthropic-agent-skills`,
		1)
	pi := NewPluginInstaller(cli)

	res := pi.installOne(context.Background(), "claude", t.TempDir(), PluginDecl{
		Source: "document-skills@anthropic-agent-skills",
	})

	assert.Equal(t, PluginInstallStatusInstalled, res.Status)
	assert.Empty(t, res.Stderr)
}

func TestInstallOne_GenuineErrorStillFails(t *testing.T) {
	cli := writeFakeCLIExit(t, `echo Error: marketplace not found`, 1)
	pi := NewPluginInstaller(cli)

	res := pi.installOne(context.Background(), "claude", t.TempDir(), PluginDecl{
		Source: "missing@unknown-marketplace",
	})

	assert.Equal(t, PluginInstallStatusFailed, res.Status)
	assert.Contains(t, res.Stderr, "marketplace not found")
}
