package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

type pairingOptions struct {
	mode, keys, identity, state string
	pinParam                    bool
}

func (o *pairingOptions) flags() {
	flag.StringVar(&o.mode, "pairing", "token", "pairing method: token or ssh")
	flag.StringVar(&o.keys, "ssh-authorized-keys", "/data/params/d/GithubSshKeys", "sender's openpilot SSH public keys")
	flag.StringVar(&o.identity, "ssh-key", "", "receiver SSH private key (default ~/.ssh/id_ed25519)")
	flag.BoolVar(&o.pinParam, "pairing-pin-param", false, "Linux SSH sender: publish UnchainedPairingPin on SIGUSR1 instead of logging PINs")
	flag.StringVar(&o.state, "pairing-file", "", "private SSH pairing state file")
}

func (o pairingOptions) setup(c *config, send bool, tokenFile string) error {
	if o.pinParam && (!send || o.mode != "ssh") {
		return fmt.Errorf("-pairing-pin-param requires an SSH sender")
	}
	if o.mode == "token" {
		token, err := loadToken(tokenFile, send)
		c.token = token
		return err
	}
	if o.mode != "ssh" || tokenFile != "" {
		return fmt.Errorf("choose -pairing token or ssh; -token-file requires token mode")
	}
	p := &sshPairing{keys: o.keys, path: o.state, listener: make(chan struct{}, 1)}
	if o.pinParam {
		p.pinDir = "/data/params/d"
	}
	c.pairing = p
	if !send {
		return p.initReceiver(o.identity)
	}
	return p.initSender()
}

func (p *sshPairing) initSender() error {
	if p.path == "" {
		var err error
		p.path, err = defaultSSHStatePath()
		if err != nil {
			return err
		}
	}
	if _, err := p.authorized(); err != nil {
		return err
	}
	root, err := loadToken(p.path, true)
	if err != nil {
		return err
	}
	p.secret = root
	return p.rotate(nil)
}

type sshPairing struct {
	keys, path, secret string
	pinDir             string
	wake               chan struct{}
	expiry             *time.Timer
	signer             ssh.Signer
	next               atomic.Uint64
	mu                 sync.Mutex
	pin                *string
	seen               map[string]time.Time
	last               map[string]string
	listener           chan struct{}
}

func (p *sshPairing) current() *string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pinDir != "" && p.expiry == nil {
		return nil
	}
	return p.pin
}

func (p *sshPairing) rotate(old *string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old != nil && p.pinDir != "" && p.expiry == nil {
		return fmt.Errorf("pairing PIN expired")
	}
	return p.rotateLocked(old)
}

func (p *sshPairing) rotateLocked(old *string) error {
	if p.pin != old {
		return fmt.Errorf("pairing PIN already used")
	}
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(100000000))
		if err != nil {
			return err
		}
		pin := fmt.Sprintf("%08d", n)
		if old == nil || pin != *old {
			p.pin = &pin
			if p.pinDir == "" {
				log.Printf("SSH pairing PIN: %s", pin)
			} else if old != nil && p.expiry != nil {
				p.hidePIN()
			}
			return nil
		}
	}
}

func (p *sshPairing) authorized() ([]ssh.PublicKey, error) {
	data, err := os.ReadFile(p.keys)
	if err != nil {
		return nil, err
	}
	var keys []ssh.PublicKey
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		key, _, options, _, err := ssh.ParseAuthorizedKey(line)
		if err == nil && len(options) == 0 {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no usable public keys in %s", p.keys)
	}
	return keys, nil
}

func (p *sshPairing) credential(key ssh.PublicKey) string {
	mac := hmac.New(sha256.New, []byte(p.secret))
	mac.Write(key.Marshal())
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *sshPairing) initReceiver(identity string) error {
	home, err := os.UserHomeDir()
	if err != nil && (identity == "" || p.path == "") {
		return err
	}
	if identity == "" {
		identity = filepath.Join(home, ".ssh", "id_ed25519")
	}
	data, err := os.ReadFile(identity)
	if err != nil {
		return err
	}
	p.signer, err = readSigner(data)
	if err != nil {
		return fmt.Errorf("read SSH key: %w", err)
	}
	if p.path == "" {
		p.path, err = receiverPairPath(home)
		if err != nil {
			return err
		}
	}
	return p.loadReceiver()
}

func receiverPairPath(home string) (string, error) {
	old := filepath.Join(home, ".local", "state", "unchained", "ssh.pair")
	if !onComma() {
		return old, nil
	}
	path := filepath.Join(commaStateDir, "ssh.pair")
	return path, migrateLegacyFile(path, old)
}

func readSigner(data []byte) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(data)
	var locked *ssh.PassphraseMissingError
	if !errors.As(err, &locked) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return signer, err
	}
	passphrase, err := readSecret("SSH key passphrase: ")
	if err != nil {
		return nil, err
	}
	defer clear(passphrase)
	return ssh.ParsePrivateKeyWithPassphrase(data, passphrase)
}

func readSecret(prompt string) ([]byte, error) {
	fmt.Fprint(os.Stderr, prompt)
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		defer fmt.Fprintln(os.Stderr)
		return term.ReadPassword(fd)
	}
	in := bufio.NewScanner(os.Stdin)
	in.Scan()
	return in.Bytes(), in.Err()
}

func (p *sshPairing) loadReceiver() error {
	secret, err := loadToken(p.path, false)
	if !os.IsNotExist(err) {
		p.secret = secret
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	input, err := readSecret("Enter the sender's 8-digit SSH pairing PIN: ")
	if err != nil {
		return err
	}
	pin := string(input)
	if len(pin) != 8 || strings.Trim(pin, "0123456789") != "" {
		return fmt.Errorf("expected exactly eight PIN digits")
	}
	p.pin = &pin
	return nil
}
