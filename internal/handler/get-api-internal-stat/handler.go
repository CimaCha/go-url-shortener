package get_api_internal_stat

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"

	"github.com/CimaCha/go-url-shortener/internal/model"
	"go.uber.org/zap"
)

// StatProvider lists the URLs and users stat.
type StatProvider interface {
	GetInternalStat(ctx context.Context) (*model.InternalStats, error)
}

// Handler serves internal service statistics.
type Handler struct {
	log     zap.Logger
	service StatProvider
	clients *net.IPNet
	proxies *net.IPNet
}

// NewHandler creates the statistics handler and validates the client and proxy subnets.
func NewHandler(log zap.Logger, service StatProvider, trustedSubnet, trustedProxySubnet string) (Handler, error) {
	clients, err := parseSubnet("TRUSTED_SUBNET", trustedSubnet)
	if err != nil {
		return Handler{}, err
	}
	proxies, err := parseSubnet("TRUSTED_PROXY_SUBNET", trustedProxySubnet)
	if err != nil {
		return Handler{}, err
	}
	return Handler{log: log, service: service, clients: clients, proxies: proxies}, nil
}

func parseSubnet(setting, value string) (*net.IPNet, error) {
	if value == "" {
		return nil, nil
	}
	_, subnet, err := net.ParseCIDR(value)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", setting, err)
	}
	return subnet, nil
}

func (h Handler) allowsRequest(req *http.Request) bool {
	if h.clients == nil || h.proxies == nil {
		return false
	}
	peer, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil || !h.proxies.Contains(net.ParseIP(peer)) {
		return false
	}
	addresses := req.Header.Values("X-Real-IP")
	return len(addresses) == 1 && h.clients.Contains(net.ParseIP(addresses[0]))
}

// ServeHTTP returns the number of short URLs and their owners.
func (h Handler) ServeHTTP(res http.ResponseWriter, req *http.Request) {
	if !h.allowsRequest(req) {
		http.Error(res, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	internalStat, err := h.service.GetInternalStat(req.Context())
	if err != nil {
		h.log.Error("can't retrieve internal statistics", zap.Error(err))
		http.Error(res, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if internalStat == nil {
		res.WriteHeader(http.StatusNoContent)
		return
	}

	responseBody, err := json.Marshal(internalStat)
	if err != nil {
		http.Error(res, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	res.Header().Set("Content-Type", "application/json")
	_, _ = res.Write(responseBody)
}
