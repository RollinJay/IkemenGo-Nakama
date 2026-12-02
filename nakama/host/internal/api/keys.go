package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// KeyChangeNote is shown with every key operation: the key-change list is served until the
// next change to the list or until the weekly republish (creator.RepublishAfter, 7 days),
// whichever comes first (an accepted v1 limit).
const KeyChangeNote = "The key-change list stays published until the next change to the list, or for 7 days at most. " +
	"After a recovery or a revoked key, avoid list edits (approving, pausing or removing hosts, ranking changes) for 7 days, " +
	"so players who rarely go online still receive it. Waiting longer than 7 days gains nothing."

// keyRequest is the body of the key operations, as JSON (files in base64) or as a multipart
// form (files as file parts, the rest as fields).
type keyRequest struct {
	Passphrase         string   `json:"passphrase"`
	File               []byte   `json:"file"` // a root .ikkey (default: keys/root.ikkey)
	RecoveryFile       []byte   `json:"recovery_file"`
	RecoveryPassphrase string   `json:"recovery_passphrase"`
	NewPassphrase      string   `json:"new_passphrase"`
	Days               int      `json:"days"`
	Revoke             []string `json:"revoke"`
	NewRoot            bool     `json:"new_root"`
	KeepRoot           *bool    `json:"keep_root"`
	RecoverySkip       bool     `json:"recovery_skip"`
	SkipUnderstood     bool     `json:"recovery_skip_understood"`
	RecoverySaved      bool     `json:"recovery_saved"`
}

const maxKeyFile = 64 << 10

func readKeyRequest(r *http.Request) (keyRequest, error) {
	var k keyRequest
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct != "multipart/form-data" {
		return k, decode(r, &k)
	}
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return k, badRequest("the form is too large or broken")
	}
	defer r.MultipartForm.RemoveAll()
	f := r.MultipartForm
	val := func(name string) string {
		if v := f.Value[name]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	file := func(name string) ([]byte, error) {
		fh := f.File[name]
		if len(fh) == 0 {
			return nil, nil
		}
		x, err := fh[0].Open()
		if err != nil {
			return nil, err
		}
		defer x.Close()
		b, err := io.ReadAll(io.LimitReader(x, maxKeyFile+1))
		if err != nil || len(b) > maxKeyFile {
			return nil, badRequest("%s is not a key file", name)
		}
		return b, nil
	}
	var err error
	if k.File, err = file("file"); err != nil {
		return k, err
	}
	if k.RecoveryFile, err = file("recovery_file"); err != nil {
		return k, err
	}
	k.Passphrase, k.RecoveryPassphrase, k.NewPassphrase = val("passphrase"), val("recovery_passphrase"), val("new_passphrase")
	k.Days, _ = strconv.Atoi(val("days"))
	k.NewRoot = val("new_root") == "true" || val("new_root") == "1"
	for _, v := range f.Value["revoke"] {
		for _, key := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' }) {
			k.Revoke = append(k.Revoke, key)
		}
	}
	return k, nil
}

// unlockRoot opens the root key from the request's file or keys/root.ikkey.
func (s *Server) unlockRoot(k keyRequest) (*store.Unlocked, error) {
	if k.File == nil && !s.st.HasLocalRoot() {
		return nil, errf(http.StatusBadRequest, "no_root_file", "the root key is not kept on this computer; give its backup file")
	}
	u, err := s.st.UnlockRoot(k.Passphrase, k.File)
	if err != nil {
		return nil, err
	}
	if u.Kind != store.KindRootKey {
		u.Close()
		return nil, badRequest("that is not a root key file")
	}
	return u, nil
}

// cosigners opens the recovery file when one is given.
func cosigners(k keyRequest) ([]*store.Unlocked, error) {
	if k.RecoveryFile == nil {
		return nil, nil
	}
	u, err := store.OpenKeyFile(k.RecoveryFile, k.RecoveryPassphrase)
	if err != nil {
		return nil, err
	}
	return []*store.Unlocked{u}, nil
}

func closeAll(us []*store.Unlocked) {
	for _, u := range us {
		u.Close()
	}
}

// keyInfo is GET /api/key: the Keys card.
func (s *Server) keyInfo(r *http.Request) (any, error) {
	v, err := s.creatorView()
	if err != nil {
		return nil, err
	}
	if v == nil {
		return map[string]any{"keys": false}, nil
	}
	return map[string]any{"keys": len(v.Roots) > 0, "creator": v, "note": KeyChangeNote,
		"renew_needs_recovery": s.renewNeedsRecovery()}, nil
}

// renewNeedsRecovery reports whether renewing or replacing the publishing key needs the
// recovery key's co-signature (creator.ErrRecoveryCosign): the root that would sign is not one
// the zips in players' hands ship, as after a recovery that made a new root or after
// add-root. The root kept on this computer decides; without one, any such root does, since
// the backup file the creator gives may be the new one.
func (s *Server) renewNeedsRecovery() bool {
	ck, err := s.st.LoadCreatorKeys()
	if err != nil || len(ck.Recovery) == 0 {
		return false
	}
	ls, err := creator.LoadListState(s.st)
	if err != nil || len(ls.ShippedRoots) == 0 {
		return false
	}
	unshipped := func(k string) bool { return !slices.Contains(ls.ShippedRoots, k) }
	if s.st.HasLocalRoot() {
		var head struct {
			Public string `json:"public"`
		}
		if b, err := os.ReadFile(s.st.Path("keys", "root.ikkey")); err == nil && json.Unmarshal(b, &head) == nil && head.Public != "" {
			return unshipped(head.Public)
		}
	}
	return slices.ContainsFunc(ck.Roots, unshipped)
}

// cosignError turns creator.ErrRecoveryCosign into an answer the Keys page recognises.
func cosignError(err error) error {
	if errors.Is(err, creator.ErrRecoveryCosign) {
		return &Error{Status: http.StatusBadRequest, Code: "recovery_cosign",
			Detail: "this also needs your recovery key, because the game zips your players have do not know your newest root key yet: give the recovery file and its passphrase"}
	}
	return err
}

// keySetup is POST /api/key/setup: the creator keys and the first list (the wizard's keys
// step outside the wizard).
func (s *Server) keySetup(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	var in struct {
		RootPassphrase     string `json:"root_passphrase"`
		RecoveryPassphrase string `json:"recovery_passphrase"`
	}
	in.RootPassphrase, in.RecoveryPassphrase = k.Passphrase, k.RecoveryPassphrase
	s.opMu.Lock()
	defer s.opMu.Unlock()
	ws := &WizardState{Flow: FlowCreator}
	ws.Answers.RootKey.KeepOnDisk = k.KeepRoot
	ws.Answers.RecoveryKey = RecoveryKeyAnswers{Skip: k.RecoverySkip, SkipUnderstood: k.SkipUnderstood, Saved: k.RecoverySaved}
	if id, err := s.creatorServer(); err == nil {
		if _, gs, err := s.st.Settings(id); err == nil {
			ws.Answers.Game = gs.Game
		}
	}
	return s.stepKeys(r.Context(), ws, Secrets{RootPassphrase: in.RootPassphrase, RecoveryPassphrase: in.RecoveryPassphrase})
}

// keyRoot is POST /api/key/root {passphrase}: a download of keys/root.ikkey (the backup), after
// checking the passphrase opens it.
func (s *Server) keyRoot(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	if !s.st.HasLocalRoot() {
		return nil, errf(http.StatusNotFound, "no_root", "the root key is not kept on this computer")
	}
	u, err := s.st.UnlockRoot(k.Passphrase, nil)
	if err != nil {
		return nil, err
	}
	u.Close()
	b, err := os.ReadFile(s.st.Path("keys", "root.ikkey"))
	if err != nil {
		return nil, err
	}
	return rawAnswer{contentType: "application/octet-stream", filename: "root.ikkey", body: b}, nil
}

// keyRecovery is POST /api/key/recovery {passphrase}: makes the recovery key when the setup
// skipped it, and answers with its file (the private key is then forgotten). Zips made from
// now on ship its public key.
func (s *Server) keyRecovery(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	if len(k.Passphrase) < store.MinPassphrase {
		return nil, badRequest("the passphrase needs at least %d characters", store.MinPassphrase)
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	ck, err := s.st.LoadCreatorKeys()
	if err != nil {
		return nil, err
	}
	if len(ck.Roots) == 0 {
		return nil, errf(http.StatusConflict, "no_keys", "make the root key first")
	}
	if len(ck.Recovery) > 0 {
		return nil, errf(http.StatusConflict, "recovery_exists", "a recovery key exists; its file is never kept on this computer")
	}
	pub, file, err := store.NewRecoveryKey(k.Passphrase)
	if err != nil {
		return nil, err
	}
	ck.Recovery = []string{hostproto.FormatPublicKey(pub)}
	if err := s.st.SaveCreatorKeys(ck); err != nil {
		return nil, err
	}
	name := "recovery.ikkey"
	if id, err := s.creatorServer(); err == nil {
		if _, gs, err := s.st.Settings(id); err == nil {
			name = gs.Game + "-recovery.ikkey"
		}
	}
	return rawAnswer{contentType: "application/octet-stream", filename: name, body: file}, nil
}

// keyDelegate is POST /api/key/delegate {passphrase, file?, days, recovery_file?,
// recovery_passphrase?}: renews the publishing key's delegation and publishes.
func (s *Server) keyDelegate(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	root, err := s.unlockRoot(k)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	co, err := cosigners(k)
	if err != nil {
		return nil, err
	}
	defer closeAll(co)
	if err := creator.Delegate(s.st, root, k.Days, co...); err != nil {
		return nil, cosignError(err)
	}
	d, err := creator.DelegationStatus(s.st, timeNow())
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "delegation": d}, nil
}

// keyImport is POST /api/key/import (multipart "file", or JSON {file}): puts a root key backup
// back on this computer.
func (s *Server) keyImport(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	if len(k.File) == 0 {
		return nil, badRequest("give the root.ikkey file")
	}
	var head struct {
		Kind   string `json:"kind"`
		Public string `json:"public"`
	}
	if json.Unmarshal(k.File, &head) != nil || head.Kind != store.KindRootKey {
		return nil, badRequest("that is not a root key file")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	ck, err := s.st.LoadCreatorKeys()
	if err != nil {
		return nil, err
	}
	if len(ck.Roots) > 0 && !slices.Contains(ck.Roots, head.Public) {
		return nil, badRequest("that root key is not one of this game's root keys")
	}
	if k.Passphrase != "" {
		u, err := store.OpenKeyFile(k.File, k.Passphrase)
		if err != nil {
			return nil, err
		}
		u.Close()
	}
	if err := s.st.ImportRootKey(k.File); err != nil {
		return nil, err
	}
	return nil, nil
}

// keyRecover is POST /api/key/recover (multipart: recovery_file, recovery_passphrase, revoke,
// new_root, new_passphrase): the recovery-key operation (spec §6.2 6-7). A new root's file
// comes back for the creator to keep.
func (s *Server) keyRecover(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	if len(k.RecoveryFile) == 0 {
		return nil, badRequest("give the recovery file")
	}
	if k.NewRoot && len(k.NewPassphrase) < store.MinPassphrase {
		return nil, badRequest("the new root key's passphrase needs at least %d characters", store.MinPassphrase)
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	rec, err := store.OpenKeyFile(k.RecoveryFile, k.RecoveryPassphrase)
	if err != nil {
		return nil, err
	}
	defer rec.Close()
	if rec.Kind != store.KindRecoveryKey {
		return nil, badRequest("that is not a recovery key file")
	}
	file, err := creator.Recover(s.st, rec, k.Revoke, k.NewRoot, k.NewPassphrase)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "new_root_file": file, "new_root_file_name": "root.ikkey", "note": KeyChangeNote}, nil
}

// keyRevokePublishing is POST /api/key/revoke-publishing {passphrase, file?, recovery_file?,
// recovery_passphrase?}: a stolen publishing key (spec §3.1).
func (s *Server) keyRevokePublishing(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	root, err := s.unlockRoot(k)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	co, err := cosigners(k)
	if err != nil {
		return nil, err
	}
	defer closeAll(co)
	if err := creator.RevokePublishing(s.st, root, co...); err != nil {
		return nil, cosignError(err)
	}
	return map[string]any{"ok": true, "note": KeyChangeNote}, nil
}

// keyAddRoot is POST /api/key/add-root {passphrase, file?, recovery_file?,
// recovery_passphrase?, new_passphrase}: the planned root rotation (spec §3.1).
func (s *Server) keyAddRoot(r *http.Request) (any, error) {
	k, err := readKeyRequest(r)
	if err != nil {
		return nil, err
	}
	if len(k.NewPassphrase) < store.MinPassphrase {
		return nil, badRequest("the new root key's passphrase needs at least %d characters", store.MinPassphrase)
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	var signers []*store.Unlocked
	defer func() { closeAll(signers) }()
	if k.Passphrase != "" {
		root, err := s.unlockRoot(k)
		if err != nil {
			return nil, err
		}
		signers = append(signers, root)
	}
	co, err := cosigners(k)
	if err != nil {
		return nil, err
	}
	signers = append(signers, co...)
	if len(signers) == 0 {
		return nil, badRequest("unlock a root key or the recovery key")
	}
	file, err := creator.AddRoot(s.st, signers, k.NewPassphrase)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "new_root_file": file, "new_root_file_name": "root-new.ikkey", "note": KeyChangeNote}, nil
}
