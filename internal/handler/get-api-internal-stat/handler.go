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

// Stater lists the URLs and users stat.
type Stater interface {
	GetInternalStat(ctx context.Context) (*model.InternalStats, error)
}

// Handler serves internal service statistics.
type Handler struct {
	log     zap.Logger
	service Stater
	trusted *net.IPNet
}

// NewHandler creates the statistics handler and validates the trusted subnet.
func NewHandler(log zap.Logger, service Stater, trustedSubnet string) (Handler, error) {
	h := Handler{log: log, service: service}
	if trustedSubnet == "" {
		return h, nil
	}
	_, subnet, err := net.ParseCIDR(trustedSubnet)
	if err != nil {
		return Handler{}, fmt.Errorf("invalid TRUSTED_SUBNET: %w", err)
	}
	h.trusted = subnet
	return h, nil
}

// ServeHTTP returns the number of short URLs and their owners.
func (h Handler) ServeHTTP(res http.ResponseWriter, req *http.Request) {
	addresses := req.Header.Values("X-Real-IP")
	if h.trusted == nil || len(addresses) != 1 || !h.trusted.Contains(net.ParseIP(addresses[0])) {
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
