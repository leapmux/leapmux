package loopbackauth

import (
	"net/http"
	"strings"

	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/oauthpage"
)

type callbackPageData struct {
	Title        string
	AppName      string
	OfficialIcon bool
	Monogram     string
	Success      bool
	Heading      string
	Alert        string
	Message      string
}

var callbackPageTmpl = oauthpage.Parse("loopbackCallback", "", `{{define "title"}}{{.Title}} — LeapMux{{end}}{{define "body"}}
<p class="identity">{{if .OfficialIcon}}`+oauthpage.BrandIconSVG+`{{else}}<span aria-hidden="true" class="monogram">{{.Monogram}}</span>{{end}}<strong>{{.AppName}}</strong></p>
<div class="status-heading"><span class="status-badge {{if .Success}}status-success{{else}}status-danger{{end}}" aria-hidden="true">{{if .Success}}`+oauthpage.SuccessIconSVG+`{{else}}`+oauthpage.ErrorIconSVG+`{{end}}</span><h1>{{.Heading}}</h1></div>
{{if .Alert}}<p class="alert">{{.Alert}}</p>{{end}}
<p class="muted">{{.Message}}</p>
{{end}}`)

func (a App) displayName() string {
	if name := strings.TrimSpace(a.Name); name != "" {
		return name
	}
	return "LeapMux"
}

func (a App) usesOfficialIcon() bool {
	return oauthapp.IsBuiltIn(a.ClientID) || a.Name == ControlCLI.Name || a.Name == Desktop.Name
}

func (f *Flow) writeCallbackPage(w http.ResponseWriter, status int, data callbackPageData) {
	data.AppName = f.app.displayName()
	data.OfficialIcon = f.app.usesOfficialIcon()
	data.Monogram = oauthpage.MonogramOf(data.AppName)
	oauthpage.Write(w, status, callbackPageTmpl, data, oauthpage.PolicyOptions{})
}

func (f *Flow) writeSuccessPage(w http.ResponseWriter) {
	f.writeCallbackPage(w, http.StatusOK, callbackPageData{
		Title:   "Authorization received",
		Success: true,
		Heading: "Authorization received",
		Message: "You can close this window and return to " + f.app.successName() + ".",
	})
}

func (f *Flow) writeErrorPage(w http.ResponseWriter, status int, heading, alert, message string) {
	f.writeCallbackPage(w, status, callbackPageData{
		Title:   heading,
		Heading: heading,
		Alert:   alert,
		Message: message,
	})
}
