package core

import "strings"

// Set by the nsgo tool with -ldflags -X from nsgo.yaml; appRelease is "1"
// in builds of nsgo build, and appURLSchemes holds comma-separated url_schemes.
var appID, appName, appVersion, appBuild, appRelease, appURLSchemes string

// AppInfo is the app's identity as nsgo.yaml gives it.
type AppInfo struct {
	// ID and Name are nsgo.yaml's id and name. In a Flatpak, ID is the installed app's ID.
	ID, Name string
	// Version is nsgo.yaml's version, and Build the build's number:
	// build_number, else Version. Both are "" where nsgo.yaml has none.
	Version, Build string
	// Development is true unless nsgo build built the app: under nsgo dev,
	// nsgo test and a plain go build.
	Development bool
}

// App returns the running app’s identity.
func App() AppInfo {
	return AppInfo{ID: appID, Name: appName, Version: appVersion, Build: appBuild, Development: appRelease != "1"}
}

// appSchemes returns the lowercase URL schemes declared in nsgo.yaml's url_schemes.
func appSchemes() []string {
	if appURLSchemes == "" {
		return nil
	}
	var out []string
	for s := range strings.SplitSeq(appURLSchemes, ",") {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}
