package store

import "errors"

// STAGING (session-unification Phase 1): legacy domains removed from the
// schema (Issue / Column / Intake / Completion / weekly etc.) keep stub
// methods so Phase 2/3 code still compiles. Phase 3 deletes these files.
var errLegacyDomainRemoved = errors.New("legacy domain removed in session unification (staging stub)")
