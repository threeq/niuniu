package service_test

import (
	"context"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/require"
)

func TestEnvProviderService_CreatePersistsEnabled(t *testing.T) {
	db, q := testutil.SetupDBRaw(t)
	svc := service.NewEnvProviderService(q, db, service.NewAuthz(q, db))
	p, err := svc.Create(context.Background(), store.EnvProvider{
		Name: "enabled-provider", BaseUrls: `{"openai":"https://example.invalid"}`,
		Model: "m", Enabled: 1, OwnerType: "user", OwnerID: 1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), p.Enabled, "API-created providers must persist enabled=1")

	disabled, err := svc.Create(context.Background(), store.EnvProvider{
		Name: "disabled-provider", BaseUrls: `{"openai":"https://example.invalid"}`,
		Model: "m", Enabled: 0, OwnerType: "user", OwnerID: 1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(0), disabled.Enabled)
}
