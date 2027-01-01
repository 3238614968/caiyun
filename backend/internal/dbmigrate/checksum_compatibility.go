package dbmigrate

// matchesVerifiedHistoricalChecksum recognizes one independently recovered
// historical resource, not arbitrary newline or whitespace changes. The 013 SQL
// extracted from retained Go embed.FS resources is 2444 bytes: only its final
// line ends in CRLF. The canonical 2443-byte resource ends in LF instead.
//
// Bind BOTH original byte digests to this exact version, in the upgrade
// direction only. Any edit to the embedded resource invalidates this pair.
// Do not normalize SQL, rewrite the applied record, or re-execute its statements.
// Dirty records must be rejected by the caller before considering this pair.
// See backend/docs/MIGRATION_CHECKSUM_COMPATIBILITY.md for evidence and limits.
func matchesVerifiedHistoricalChecksum(version, applied, embedded string) bool {
	return version == "013_websocket_delivery" &&
		applied == "ccef410de82d6bd2412e6869def9eca9a488d8cb977f5e7c33dc5ee511dc6a48" &&
		embedded == "931085377dfff202958e5f9eb384f1eb857a3028c5c71a1a28fd9b4246b8fba9"
}
