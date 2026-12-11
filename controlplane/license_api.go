package controlplane

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/abhishek/hardware-aware-container-orchestrator/licensing"
)

// registerLicenseRoutes adds the operator API for licensing. Deleting
// licensing from haco means deleting this call and the license*.go files.
func (svc *Service) registerLicenseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/license", svc.handleLicenseStatus)
	mux.HandleFunc("POST /v1/admin/license/key", svc.licenseWrite(svc.handleLicenseSetKey))
	mux.HandleFunc("DELETE /v1/admin/license", svc.licenseWrite(svc.handleLicenseClearKey))
	mux.HandleFunc("POST /v1/admin/license/link", svc.licenseWrite(svc.handleLicenseLink))
	mux.HandleFunc("DELETE /v1/admin/license/link", svc.licenseWrite(svc.handleLicenseUnlink))
	mux.HandleFunc("POST /v1/admin/license/refresh", svc.licenseWrite(svc.handleLicenseRefresh))
}

// licenseWrite refuses cross-site requests and answers plainly in a build
// without limits.
func (svc *Service) licenseWrite(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOriginOrNone(r) {
			writeError(w, http.StatusForbidden, errors.New("cross-site request refused"))
			return
		}
		if svc.license == nil {
			writeError(w, http.StatusConflict, errors.New("this build has no limits; there is no license to manage"))
			return
		}
		h(w, r)
	}
}

func (svc *Service) licenseStatus(r *http.Request) (LicenseStatus, error) {
	usage, err := svc.licenseUsage(r.Context())
	if err != nil {
		return LicenseStatus{}, err
	}
	if svc.license == nil {
		return LicenseStatus{Enforced: false, Limits: licensing.Unlimited(), Usage: usage}, nil
	}
	return svc.license.status(usage), nil
}

func (svc *Service) writeLicenseStatus(w http.ResponseWriter, r *http.Request, code int) {
	st, err := svc.licenseStatus(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, code, st)
}

func (svc *Service) handleLicenseStatus(w http.ResponseWriter, r *http.Request) {
	svc.writeLicenseStatus(w, r, http.StatusOK)
}

func (svc *Service) handleLicenseSetKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if _, err := svc.license.SetKey(r.Context(), req.Key); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	svc.writeLicenseStatus(w, r, http.StatusOK)
}

func (svc *Service) handleLicenseClearKey(w http.ResponseWriter, r *http.Request) {
	if err := svc.license.ClearKey(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	svc.writeLicenseStatus(w, r, http.StatusOK)
}

func (svc *Service) handleLicenseLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClusterName string `json:"cluster_name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	name := strings.TrimSpace(req.ClusterName)
	if name == "" {
		name, _ = os.Hostname()
	}
	p, err := svc.license.StartLink(r.Context(), name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (svc *Service) handleLicenseUnlink(w http.ResponseWriter, r *http.Request) {
	if err := svc.license.Unlink(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	svc.writeLicenseStatus(w, r, http.StatusOK)
}

func (svc *Service) handleLicenseRefresh(w http.ResponseWriter, r *http.Request) {
	err := svc.license.Refresh(r.Context())
	if err != nil && !errors.Is(err, errRefreshFinal) {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	svc.writeLicenseStatus(w, r, http.StatusOK)
}
