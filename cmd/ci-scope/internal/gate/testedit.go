// What the owner is asked to approve.
package gate

// TestEdit is one file of a request to the owner; a nil fingerprint means the file is not there. The JSON is the
// server's contract.
type TestEdit struct {
	Path        string  `json:"path"`
	Kind        string  `json:"kind"` // modified, added or deleted
	Fingerprint *string `json:"fingerprint"`
	Previous    *string `json:"previous"`
}
