// Copyright 2014 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServerRoutes(t *testing.T) {
	app := newApp()
	handler, ok := app.(http.Handler)
	if !ok {
		t.Fatalf("newApp() returned %T, expected http.Handler", app)
	}

	tests := []struct {
		name     string
		target   string
		wantCode int
		wantCT   string
		wantBody string
	}{
		{
			name:     "spa root without slash",
			target:   "/iam",
			wantCode: http.StatusOK,
			wantCT:   "text/html",
			wantBody: "<html",
		},
		{
			name:     "spa root with slash",
			target:   "/iam/",
			wantCode: http.StatusOK,
			wantCT:   "text/html",
			wantBody: "<html",
		},
		{
			name:     "spa deep route fallback",
			target:   "/iam/auth/sign-in",
			wantCode: http.StatusOK,
			wantCT:   "text/html",
			wantBody: "<html",
		},
		{
			name:     "missing static asset returns 404",
			target:   "/iam/assets/nonexistent.js",
			wantCode: http.StatusNotFound,
		},
		{
			name:     "api route beats catch-all",
			target:   "/iam/v2/auth/sys/info",
			wantCode: http.StatusOK,
			wantCT:   "application/json",
			wantBody: `"code":"200"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("GET %s status = %d, want %d (body=%q)", tc.target, rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantCT != "" && !strings.Contains(rec.Header().Get("Content-Type"), tc.wantCT) {
				t.Fatalf("GET %s Content-Type = %q, want substring %q", tc.target, rec.Header().Get("Content-Type"), tc.wantCT)
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("GET %s body missing %q (got=%q)", tc.target, tc.wantBody, rec.Body.String())
			}
		})
	}
}
