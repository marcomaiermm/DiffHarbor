package ticket

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Open goes to the backlog, or the first column of open work; a key that may only read says so.
func TestOpen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ColumnID           int
			Title, Description string
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch r.Method + " " + r.URL.Path {
		case "GET /projects/WID", "GET /projects/RO":
			fmt.Fprint(w, `{"columns":[{"id":1,"name":"Doing","stateType":"started"},{"id":2,"name":"Todo","stateType":"unstarted"},{"id":3,"name":"Later","stateType":"backlog"}]}`)
		case "POST /projects/WID/issues":
			if in.ColumnID != 3 || in.Title != "t" || in.Description != "b" || r.Header.Get("x-api-key") != "k" {
				t.Errorf("sent %+v", in)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"identifier":"WID-12"}`)
		default:
			http.Error(w, `{"error":"Forbidden"}`, http.StatusForbidden)
		}
	}))
	defer srv.Close()
	URL, APIKey = srv.URL, "k"
	defer func() { URL, APIKey = "", "" }()
	if key, _, err := Open(t.Context(), "WID", "t", "b"); key != "WID-12" || err != nil {
		t.Errorf("%q %v", key, err)
	}
	if _, _, err := Open(t.Context(), "RO", "t", "b"); !errors.Is(err, ErrRefused) {
		t.Errorf("read-only: %v", err)
	}
}

func TestOpenLinear(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Variables struct {
				Key   string
				Input map[string]string
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		switch {
		case q.Variables.Key == "ENG":
			fmt.Fprint(w, `{"data":{"teams":{"nodes":[{"id":"u1"}]}}}`)
		case q.Variables.Key == "RO":
			fmt.Fprint(w, `{"data":{"teams":{"nodes":[{"id":"u2"}]}}}`)
		case q.Variables.Input["teamId"] == "u1" && q.Variables.Input["title"] == "t" && q.Variables.Input["description"] == "b":
			fmt.Fprint(w, `{"data":{"issueCreate":{"issue":{"identifier":"ENG-5","url":"https://linear.app/x/issue/ENG-5"}}}}`)
		case q.Variables.Input["teamId"] == "u2":
			fmt.Fprint(w, `{"errors":[{"message":"Invalid scope: write required"}],"data":null}`)
		default:
			fmt.Fprint(w, `{"data":{"teams":{"nodes":[]}}}`)
		}
	}))
	defer srv.Close()
	was := linearURL
	linearURL, LinearKey = srv.URL, "lin_k"
	defer func() { linearURL, LinearKey = was, "" }()
	if key, url, err := Open(t.Context(), "ENG", "t", "b"); key != "ENG-5" || url != "https://linear.app/x/issue/ENG-5" || err != nil {
		t.Errorf("%q %q %v", key, url, err)
	}
	if _, _, err := Open(t.Context(), "NONE", "t", "b"); !errors.Is(err, ErrRefused) {
		t.Errorf("no team: %v", err)
	}
	if key, _, err := Open(t.Context(), "RO", "t", "b"); key != "" || err == nil {
		t.Errorf("read-only: %q %v", key, err)
	}
}
