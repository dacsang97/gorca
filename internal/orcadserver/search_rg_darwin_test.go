//go:build darwin

package orcadserver

func testParseProcArgs2(raw []byte) string {
	return parseDarwinProcArgs2(raw)
}
