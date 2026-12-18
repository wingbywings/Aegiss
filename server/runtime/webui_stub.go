//go:build !embedui

package runtimeapi

import "net/http"

func (a *aegissAPI) attachConsole(_ *http.ServeMux) {}
