package get_api_internal_stat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/CimaCha/go-url-shortener/internal/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type statsSource func(context.Context) (*model.InternalStats, error)

func (s statsSource) GetInternalStat(ctx context.Context) (*model.InternalStats, error) {
	return s(ctx)
}

func TestInternalStatsAccess(t *testing.T) {
	const trusted = "192.0.2.0/24"
	const proxy = "198.51.100.10/32"
	const proxyPeer = "198.51.100.10:12345"
	for _, tt := range []struct {
		name, subnet, proxies, peer string
		headers                     []string
		status                      int
	}{
		{name: "disabled without header", status: http.StatusForbidden},
		{name: "disabled without client subnet", proxies: proxy, peer: proxyPeer, headers: []string{"192.0.2.10"}, status: http.StatusForbidden},
		{name: "disabled without proxy subnet", subnet: trusted, peer: proxyPeer, headers: []string{"192.0.2.10"}, status: http.StatusForbidden},
		{name: "IPv4 in CIDR", subnet: trusted, proxies: proxy, peer: proxyPeer, headers: []string{"192.0.2.10"}, status: http.StatusOK},
		{name: "direct client cannot supply X-Real-IP", subnet: trusted, proxies: proxy, peer: "192.0.2.10:12345", headers: []string{"192.0.2.10"}, status: http.StatusForbidden},
		{name: "invalid peer address", subnet: trusted, proxies: proxy, peer: "198.51.100.10", headers: []string{"192.0.2.10"}, status: http.StatusForbidden},
		{name: "header outside CIDR", subnet: trusted, proxies: proxy, peer: proxyPeer, headers: []string{"198.51.100.10"}, status: http.StatusForbidden},
		{name: "IPv6 in CIDR", subnet: "2001:db8:1::/48", proxies: "2001:db8:2::1/128", peer: "[2001:db8:2::1]:12345", headers: []string{"2001:db8:1::1"}, status: http.StatusOK},
		{name: "missing header", subnet: trusted, proxies: proxy, peer: proxyPeer, status: http.StatusForbidden},
		{name: "invalid IP", subnet: trusted, proxies: proxy, peer: proxyPeer, headers: []string{"invalid"}, status: http.StatusForbidden},
		{name: "multiple IP headers", subnet: trusted, proxies: proxy, peer: proxyPeer, headers: []string{"192.0.2.10", "192.0.2.11"}, status: http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			handler, err := NewHandler(*zap.NewNop(), statsSource(func(context.Context) (*model.InternalStats, error) {
				calls++
				return &model.InternalStats{URLs: 2, Users: 1}, nil
			}), tt.subnet, tt.proxies)
			require.NoError(t, err)
			request := httptest.NewRequest(http.MethodGet, "/api/internal/stats", nil)
			if tt.peer != "" {
				request.RemoteAddr = tt.peer
			}
			for _, header := range tt.headers {
				request.Header.Add("X-Real-IP", header)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			require.Equal(t, tt.status, response.Code)
			if tt.status == http.StatusOK {
				require.Equal(t, 1, calls)
				require.Equal(t, "application/json", response.Header().Get("Content-Type"))
				require.JSONEq(t, `{"urls":2,"users":1}`, response.Body.String())
			} else {
				require.Zero(t, calls)
			}
		})
	}
}

func TestInternalStatsRejectsInvalidSubnet(t *testing.T) {
	_, err := NewHandler(*zap.NewNop(), nil, "invalid", "")
	require.ErrorContains(t, err, "invalid TRUSTED_SUBNET:")
	_, err = NewHandler(*zap.NewNop(), nil, "", "invalid")
	require.ErrorContains(t, err, "invalid TRUSTED_PROXY_SUBNET:")
}
