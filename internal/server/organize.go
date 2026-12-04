package server

import (
	"errors"
	"net/http"
)

type OrganizeResult struct {
	Organized int               `json:"organized"`
	Review    int               `json:"review"`
	Unchanged int               `json:"unchanged"`
	PlanIDs   []string          `json:"plan_ids"`
	Problems  []OrganizeProblem `json:"problems"`
}

type OrganizeProblem struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

func (s *Server) organize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("no paths"))
		return
	}
	if s.Organize == nil {
		writeError(w, http.StatusNotImplemented, errors.New("this server cannot organize files"))
		return
	}
	res, err := s.Organize(r.Context(), req.Paths)
	if err != nil {
		writeError(w, statusFor(err), err)
		return
	}
	res.PlanIDs = nonNil(res.PlanIDs)
	res.Problems = nonNil(res.Problems)
	writeJSON(w, res)
}
