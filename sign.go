package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Approvals use OpenSSH's own signature format (SSHSIG), so anyone can check
// them with ssh-keygen and does not have to trust this program.
const (
	sigNamespace  = "ruleseal-approval"
	sigMagic      = "SSHSIG"
	minPassphrase = 12
)

type sigBody struct {
	Version   uint32
	PublicKey []byte
	Namespace string
	Reserved  string
	HashAlg   string
	Signature []byte
}

type sigInput struct {
	Namespace string
	Reserved  string
	HashAlg   string
	Hash      []byte
}

func signedBytes(msg []byte) []byte {
	h := sha512.Sum512(msg)
	return append([]byte(sigMagic), ssh.Marshal(sigInput{sigNamespace, "", "sha512", h[:]})...)
}

func signMessage(s ssh.Signer, msg []byte) ([]byte, error) {
	sig, err := s.Sign(rand.Reader, signedBytes(msg))
	if err != nil {
		return nil, err
	}
	return armor(append([]byte(sigMagic), ssh.Marshal(sigBody{1, s.PublicKey().Marshal(), sigNamespace, "", "sha512", ssh.Marshal(sig)})...)), nil
}

func armor(body []byte) []byte {
	enc := base64.StdEncoding.EncodeToString(body)
	var b strings.Builder
	b.WriteString("-----BEGIN SSH SIGNATURE-----\n")
	for len(enc) > 70 {
		b.WriteString(enc[:70] + "\n")
		enc = enc[70:]
	}
	b.WriteString(enc + "\n-----END SSH SIGNATURE-----\n")
	return []byte(b.String())
}

// noSpace drops the only thing that may differ between two readings of the same
// signature file: where its lines end.
func noSpace(b []byte) string { return strings.Join(strings.Fields(string(b)), "") }

// verifyMessage returns the key that signed msg.
func verifyMessage(msg, armored []byte) (ssh.PublicKey, error) {
	bad := errors.New("signature is not valid")
	block, _ := pem.Decode(armored)
	if block == nil || block.Type != "SSH SIGNATURE" || !bytes.HasPrefix(block.Bytes, []byte(sigMagic)) {
		return nil, bad
	}
	// Nothing but the signature may be in the file, or people could take other
	// text next to it for signed text.
	if noSpace(armored) != noSpace(armor(block.Bytes)) {
		return nil, bad
	}
	var body sigBody
	if err := ssh.Unmarshal(block.Bytes[len(sigMagic):], &body); err != nil {
		return nil, bad
	}
	if body.Version != 1 || body.Namespace != sigNamespace || body.HashAlg != "sha512" || body.Reserved != "" {
		return nil, bad
	}
	key, err := ssh.ParsePublicKey(body.PublicKey)
	if err != nil || key.Type() != ssh.KeyAlgoED25519 {
		return nil, bad
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(body.Signature, &sig); err != nil || len(sig.Rest) > 0 {
		return nil, bad
	}
	if err := key.Verify(signedBytes(msg), &sig); err != nil {
		return nil, bad
	}
	return key, nil
}

func keyLine(k ssh.PublicKey) string { return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) }

func parseKeyLine(s string) (ssh.PublicKey, error) {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil {
		return nil, err
	}
	if k.Type() != ssh.KeyAlgoED25519 {
		return nil, fmt.Errorf("only ssh-ed25519 keys are supported, not %s", k.Type())
	}
	return k, nil
}

// ---- the approver's own key, outside any repository ----

func userDir() (string, error) {
	if d, ok := os.LookupEnv("RULESEAL_HOME"); ok {
		// Falling back to the usual folder here would quietly skip the check
		// that this clone still has the approvers you set up.
		if !filepath.IsAbs(d) {
			return "", errors.New("RULESEAL_HOME must be a full path, or not set at all")
		}
		return d, nil
	}
	d, err := os.UserConfigDir()
	return filepath.Join(d, "ruleseal"), err
}

func keyPath() (string, error) {
	d, err := userDir()
	return filepath.Join(d, "approver_key"), err
}

func loadPublicKey() (ssh.PublicKey, error) {
	p, err := keyPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p + ".pub")
	if err != nil {
		return nil, err
	}
	return parseKeyLine(string(b))
}

// privateKeyExists catches a computer that only has the public half, which
// looks like a working key until the first approval.
func privateKeyExists() error {
	p, err := keyPath()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(p); err != nil {
		return fmt.Errorf("your private key is missing from %s, so you cannot approve anything here.\nCopy it from the computer where you made it. If it is lost, move %s.pub away and run: ruleseal key", p, p)
	}
	return nil
}

// tighten takes permissions away from other people on this computer.
func tighten(p string, drop os.FileMode) error {
	if runtime.GOOS == "windows" { // permissions work differently there
		return nil
	}
	fi, err := os.Stat(p)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&drop == 0 {
		return nil
	}
	if err := os.Chmod(p, fi.Mode().Perm()&^drop); err != nil {
		return fmt.Errorf("other people on this computer can get at %s, and I could not fix that: %v", p, err)
	}
	return nil
}

// keyFree reports an error if a key already exists. A lost key cannot be
// recovered, so nothing in this program may ever replace one.
func keyFree() error {
	p, err := keyPath()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(p); err == nil {
		return fmt.Errorf("there is already a key at %s, but %s.pub is missing or damaged; restore it with: ssh-keygen -y -f %q > %q", p, p, p, p+".pub")
	}
	return nil
}

func createKey(passphrase []byte) (ssh.PublicKey, error) {
	if err := keyFree(); err != nil {
		return nil, err
	}
	if len(passphrase) < minPassphrase {
		return nil, fmt.Errorf("use at least %d characters", minPassphrase)
	}
	p, err := keyPath()
	if err != nil {
		return nil, err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "ruleseal", passphrase)
	if err != nil {
		return nil, err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	if err := tighten(filepath.Dir(p), 0o022); err != nil {
		return nil, err
	}
	if err := writeAtomic(p, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	return sp, writeAtomic(p+".pub", []byte(keyLine(sp)+"\n"), 0o644)
}

func unlockKey(passphrase []byte) (ssh.Signer, error) {
	p, err := keyPath()
	if err != nil {
		return nil, err
	}
	if err := privateKeyExists(); err != nil {
		return nil, err
	}
	if err := errors.Join(tighten(filepath.Dir(p), 0o022), tighten(p, 0o077)); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	// A key without a passphrase could be used by any agent on this machine.
	if _, err := ssh.ParseRawPrivateKey(b); err == nil {
		return nil, errors.New("your approval key has no passphrase, so an agent could use it; refusing")
	}
	raw, err := ssh.ParseRawPrivateKeyWithPassphrase(b, passphrase)
	if err != nil {
		return nil, errors.New("wrong passphrase")
	}
	// The key may have been made elsewhere, with no such rule.
	if len(passphrase) < minPassphrase {
		return nil, fmt.Errorf("the passphrase on your key is shorter than %d characters, so an agent could guess it. Set a longer one with: ssh-keygen -p -f %q", minPassphrase, p)
	}
	s, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return nil, err
	}
	pub, err := loadPublicKey()
	if err != nil {
		return nil, err
	}
	if keyLine(pub) != keyLine(s.PublicKey()) {
		return nil, fmt.Errorf("%s and %s.pub do not belong together, so nobody would trust this approval; put the right pair back", p, p)
	}
	return s, nil
}
