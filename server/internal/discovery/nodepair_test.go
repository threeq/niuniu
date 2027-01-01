package discovery

import (
	"net"
	"testing"

	"github.com/hashicorp/mdns"
	"github.com/stretchr/testify/require"
)

func TestNodePairServiceFromEntryParsesTXT(t *testing.T) {
	entry := &mdns.ServiceEntry{
		Name:       "niuniu-node-mac",
		Host:       "mac.local.",
		Port:       51234,
		AddrV4:     []byte{192, 168, 1, 20},
		InfoFields: []string{"version=1.2.3", "hostname=mac", "waiting=1"},
	}
	svc := nodePairServiceFromEntry(entry)
	require.Equal(t, "niuniu-node-mac", svc.Name)
	require.Equal(t, "mac.local", svc.Host)
	require.Equal(t, "192.168.1.20", svc.IPv4)
	require.Equal(t, 51234, svc.Port)
	require.Equal(t, "1.2.3", svc.Version)
	require.Equal(t, "mac", svc.Hostname)
	require.True(t, svc.Waiting)
	require.Equal(t, "http://192.168.1.20:51234", NodePairServiceURL(svc))
}

func TestNodePairServiceWaitingFlagAndURLFallbacks(t *testing.T) {
	notWaiting := nodePairServiceFromEntry(&mdns.ServiceEntry{
		Name:       "cp",
		Port:       4000,
		AddrV4:     []byte{10, 0, 0, 2},
		InfoFields: []string{"waiting=false"},
	})
	require.False(t, notWaiting.Waiting)
	// Legacy advertisement without a waiting TXT field is treated as waiting.
	legacy := nodePairServiceFromEntry(&mdns.ServiceEntry{
		Name:   "legacy",
		Port:   4001,
		AddrV6: net.ParseIP("fe80::1"),
	})
	require.True(t, legacy.Waiting)
	require.Equal(t, "http://[fe80::1]:4001", NodePairServiceURL(legacy))
	require.Equal(t, "", NodePairServiceURL(NodePairService{Port: 0, IPv4: "10.0.0.1"}))
}

func TestPublishNodePairServiceValidation(t *testing.T) {
	_, err := PublishNodePairService("x", 0, nil)
	require.Error(t, err)
	adv, err := PublishNodePairService("niuniu-test-node-pair", 12345, []string{"waiting=1"})
	if err == nil {
		adv.Shutdown()
	}
}
