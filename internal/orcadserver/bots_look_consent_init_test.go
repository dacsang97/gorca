package orcadserver

import "os"

// Consent marks of every test go to a folder of their own, never the user's config folder.
func init() {
	dir, err := os.MkdirTemp("", "gorca-look-consent-*")
	if err != nil {
		panic(err)
	}
	lookAroundConsentDir = func() string { return dir }
}
