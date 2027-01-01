package discovery

import (
	"context"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/mdns"
)

// NodePairServiceName is the mDNS service type advertised by a desktop control
// plane that is waiting for another desktop node to join. It is deliberately
// separate from the general `_niuniu._tcp` service so that the node-only LAN
// gateway can be advertised without exposing the full control-plane server.
const NodePairServiceName = "_niuniu-node-pair._tcp"

// NodePairAdvertiser holds a live mDNS advertisement for the node-pairing LAN
// gateway. Call Shutdown to stop advertising.
type NodePairAdvertiser struct {
	server *mdns.Server
}

// NodePairService is one control plane discovered over mDNS.
type NodePairService struct {
	Name     string            `json:"name,omitempty"`
	Host     string            `json:"host,omitempty"`
	IPv4     string            `json:"ipv4,omitempty"`
	IPv6     string            `json:"ipv6,omitempty"`
	Port     int               `json:"port"`
	Version  string            `json:"version,omitempty"`
	Hostname string            `json:"hostname,omitempty"`
	Waiting  bool              `json:"waiting"`
	TXT      map[string]string `json:"txt,omitempty"`
}

// PublishNodePairService advertises a node-pairing gateway on the local
// network. txt entries are key=value strings (e.g. "version=1.0",
// "waiting=1"). Empty/zero ports are rejected.
func PublishNodePairService(instance string, port int, txt []string) (*NodePairAdvertiser, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("nodepair mdns: invalid port %d", port)
	}
	if strings.TrimSpace(instance) == "" {
		hostname, _ := os.Hostname()
		if hostname == "" {
			hostname = "niuniu"
		}
		instance = "niuniu-node-" + hostname
	}
	svc, err := mdns.NewMDNSService(instance, NodePairServiceName, "", "", port, nil, txt)
	if err != nil {
		return nil, fmt.Errorf("nodepair mdns service: %w", err)
	}
	srv, err := mdns.NewServer(&mdns.Config{Zone: svc})
	if err != nil {
		return nil, fmt.Errorf("nodepair mdns server: %w", err)
	}
	return &NodePairAdvertiser{server: srv}, nil
}

// Shutdown stops the advertisement.
func (a *NodePairAdvertiser) Shutdown() {
	if a != nil && a.server != nil {
		a.server.Shutdown()
	}
}

// DiscoverNodePairServices browses for control planes advertising
// NodePairServiceName for up to timeout (default 1s). Results are deduplicated
// and sorted for deterministic consumers. Discovery failures return whatever
// was found plus the error.
func DiscoverNodePairServices(ctx context.Context, timeout time.Duration) ([]NodePairService, error) {
	if timeout <= 0 {
		timeout = time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	entries := make(chan *mdns.ServiceEntry, 64)
	errCh := make(chan error, 1)
	go func() {
		errCh <- mdns.QueryContext(qctx, &mdns.QueryParam{
			Service:             NodePairServiceName,
			Domain:              "local.",
			Timeout:             timeout,
			Entries:             entries,
			WantUnicastResponse: true,
		})
	}()

	var out []NodePairService
	seen := map[string]bool{}
	add := func(e *mdns.ServiceEntry) {
		if e == nil {
			return
		}
		svc := nodePairServiceFromEntry(e)
		if svc.Port <= 0 {
			return
		}
		key := svc.Name + "|" + svc.Host + "|" + svc.IPv4 + "|" + svc.IPv6 + "|" + strconv.Itoa(svc.Port)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, svc)
	}

	var queryErr error
loop:
	for {
		select {
		case e, ok := <-entries:
			if !ok {
				break loop
			}
			add(e)
		case queryErr = <-errCh:
			for {
				select {
				case e, ok := <-entries:
					if !ok {
						break loop
					}
					add(e)
				default:
					break loop
				}
			}
		case <-qctx.Done():
			break loop
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IPv4 != out[j].IPv4 {
			return out[i].IPv4 < out[j].IPv4
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Port < out[j].Port
	})
	return out, queryErr
}

func nodePairServiceFromEntry(e *mdns.ServiceEntry) NodePairService {
	svc := NodePairService{
		Name: e.Name,
		Host: strings.TrimSuffix(e.Host, "."),
		Port: e.Port,
		TXT:  map[string]string{},
	}
	if e.AddrV4 != nil {
		svc.IPv4 = e.AddrV4.String()
	} else if e.Addr != nil && e.Addr.To4() != nil {
		svc.IPv4 = e.Addr.String()
	}
	if e.AddrV6IPAddr != nil && e.AddrV6IPAddr.IP != nil {
		svc.IPv6 = e.AddrV6IPAddr.IP.String()
	} else if e.AddrV6 != nil {
		svc.IPv6 = e.AddrV6.String()
	}
	fields := e.InfoFields
	if len(fields) == 0 && e.Info != "" {
		fields = strings.Split(e.Info, "\t")
	}
	for _, raw := range fields {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		key, val, ok := strings.Cut(raw, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		svc.TXT[key] = val
		switch key {
		case "version":
			svc.Version = val
		case "hostname":
			svc.Hostname = val
		case "waiting":
			switch strings.ToLower(val) {
			case "1", "true", "yes", "on":
				svc.Waiting = true
			case "0", "false", "no", "off":
				svc.Waiting = false
			}
		}
	}
	// Legacy/plain advertisements without a waiting field are treated as
	// waiting control planes so teammates on older builds still interoperate.
	if _, ok := svc.TXT["waiting"]; !ok {
		svc.Waiting = true
	}
	return svc
}

// NodePairServiceURL builds the canonical control-plane base URL for a
// discovered service, preferring IPv4.
func NodePairServiceURL(svc NodePairService) string {
	host := strings.TrimSpace(svc.IPv4)
	if host == "" {
		host = strings.TrimSpace(svc.IPv6)
	}
	if host == "" {
		host = strings.TrimSuffix(strings.TrimSpace(svc.Host), ".")
	}
	if host == "" || svc.Port <= 0 {
		return ""
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(svc.Port))
}
