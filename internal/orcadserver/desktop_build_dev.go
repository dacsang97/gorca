//go:build !gorcarelease

package orcadserver

// devBuild: a development orcad also takes the desktop built beside it for the owner's app.
// Release builds (-tags gorcarelease) never do. A variable only so tests can exercise both.
var devBuild = true
