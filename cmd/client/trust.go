package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	automatic = "automatic"
	approval  = "approval"
	trusted   = "trusted"
	revoked   = "revoked"
)

type trustOptions struct {
	dir, enrollment, approve, revoke string
	list, resetWebPassword           bool
}

func (o *trustOptions) flags() {
	flag.StringVar(&o.dir, "state-dir", "", "directory for private device identity, peer records and web credentials")
	flag.StringVar(&o.enrollment, "enrollment", automatic, "new peer policy: automatic or approval")
	flag.BoolVar(&o.resetWebPassword, "reset-web-password", false, "clear the web password and exit; stop the receiver first (CLI only)")
	flag.BoolVar(&o.list, "list-peers", false, "list peer IDs, roles and trust status and exit")
	flag.StringVar(&o.approve, "approve-peer", "", "approve a pending device ID and exit")
	flag.StringVar(&o.revoke, "revoke-peer", "", "revoke a device ID and exit")
}

func (o trustOptions) management() bool {
	return o.resetWebPassword || o.list || o.approve != "" || o.revoke != ""
}

func (o trustOptions) open(c *config) error {
	if o.enrollment != automatic && o.enrollment != approval {
		return fmt.Errorf("-enrollment must be automatic or approval")
	}
	dir, err := stateDirectory(o.dir)
	if err != nil {
		return err
	}
	c.device, err = openDevice(dir, o.enrollment)
	return err
}

func stateDirectory(dir string) (string, error) {
	switch {
	case dir != "":
		return dir, nil
	case onComma():
		return commaStateDir, nil
	case filepath.IsAbs(os.Getenv("XDG_STATE_HOME")):
		return filepath.Join(os.Getenv("XDG_STATE_HOME"), "unchained"), nil
	default:
		home, err := os.UserHomeDir()
		return filepath.Join(home, ".local", "state", "unchained"), err
	}
}

type device struct {
	db     *sql.DB
	key    ed25519.PrivateKey
	policy string
}

func openDevice(dir, policy string) (*device, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "device.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	d := &device{db: db, policy: policy}
	if err := d.init(); err != nil {
		closeLogged(db)
		return nil, err
	}
	return d, nil
}

func (d *device) init() error {
	_, err := d.db.Exec(`PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS identity (id INTEGER PRIMARY KEY, seed BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS web_password (id INTEGER PRIMARY KEY CHECK (id = 1), hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sync_devices (
 id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL UNIQUE COLLATE NOCASE, token TEXT NOT NULL UNIQUE);
CREATE TABLE IF NOT EXISTS default_device (
 id INTEGER PRIMARY KEY CHECK (id = 1), device_id TEXT NOT NULL REFERENCES sync_devices(id));
CREATE TABLE IF NOT EXISTS sync_schedules (
 device_id TEXT PRIMARY KEY REFERENCES sync_devices(id), interval_ns INTEGER NOT NULL CHECK (interval_ns > 0));
CREATE TABLE IF NOT EXISTS peers (scope TEXT, role TEXT, id TEXT, status TEXT, seen INTEGER,
 PRIMARY KEY(scope, role, id));
CREATE UNIQUE INDEX IF NOT EXISTS pinned_sender ON peers(scope) WHERE role='send' AND status='trusted'`)
	if err != nil {
		return err
	}
	var seed [ed25519.SeedSize]byte
	rand.Read(seed[:])
	if _, err := d.db.Exec(`INSERT OR IGNORE INTO identity VALUES(1, ?)`, seed[:]); err != nil {
		return err
	}
	var saved []byte
	if err := d.db.QueryRow(`SELECT seed FROM identity WHERE id=1`).Scan(&saved); err != nil {
		return err
	}
	if len(saved) != ed25519.SeedSize {
		return fmt.Errorf("invalid device identity")
	}
	d.key = ed25519.NewKeyFromSeed(saved)
	return nil
}

func (d *device) id() string { return hex.EncodeToString(d.key.Public().(ed25519.PublicKey)) }

// Pin one sender per credential. Revocation closes automatic enrollment for
// that credential so a revoked device cannot simply mint a different ID.
func (d *device) check(scope, role, id string) error {
	var status string
	err := d.db.QueryRow(`INSERT INTO peers(scope, role, id, status, seen)
VALUES(?,?,?,CASE WHEN ? OR EXISTS (
 SELECT 1 FROM peers WHERE scope=? AND (status='revoked' OR (role='send' AND status='trusted' AND ?='send'))
) THEN 'pending' ELSE 'trusted' END, ?)
ON CONFLICT(scope,role,id) DO UPDATE SET seen=excluded.seen RETURNING status`,
		scope, role, id, d.policy == approval, scope, role, time.Now().Unix()).Scan(&status)
	if err != nil {
		return err
	}
	if status != trusted {
		return fmt.Errorf("%s peer %s is %s", role, id, status)
	}
	return nil
}

func (d *device) resetWebPassword(out io.Writer) error {
	result, err := d.db.Exec(`DELETE FROM web_password WHERE id = 1`)
	if err != nil {
		return fmt.Errorf("reset web password: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = fmt.Fprintln(out, "No web password was set. Check the receiver's -state-dir.")
	} else {
		_, err = fmt.Fprintln(out, "Web password cleared. Restart the receiver and set a new password in the web UI.")
	}
	return err
}

func (o trustOptions) manage(d *device, out io.Writer) error {
	if o.resetWebPassword {
		if o.list || o.approve != "" || o.revoke != "" {
			return fmt.Errorf("-reset-web-password cannot be combined with peer operations")
		}
		return d.resetWebPassword(out)
	}
	return o.managePeers(d, out)
}

func (o trustOptions) managePeers(d *device, out io.Writer) error {
	if o.list {
		if o.approve != "" || o.revoke != "" {
			return fmt.Errorf("choose only one peer operation")
		}
		return d.list(out)
	}
	id, status := o.approve, trusted
	if o.revoke != "" {
		if id != "" {
			return fmt.Errorf("choose only one peer operation")
		}
		id, status = o.revoke, revoked
	}
	result, err := d.db.Exec(`UPDATE peers SET status=? WHERE id=? AND (status='pending' OR ?='revoked')`, status, id, status)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("no matching peer for this operation")
	}
	return err
}

func (d *device) list(out io.Writer) error {
	rows, err := d.db.Query(`SELECT id, role, status, seen FROM peers ORDER BY seen DESC`)
	if err != nil {
		return err
	}
	defer closeLogged(rows)
	if _, err := fmt.Fprintf(out, "Local device: %s\nPEER ID\tROLE\tSTATUS\tLAST SEEN\n", d.id()); err != nil {
		return err
	}
	for rows.Next() {
		var id, role, status string
		var seen int64
		if err := rows.Scan(&id, &role, &status, &seen); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, id, role, status, time.Unix(seen, 0).UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return rows.Err()
}
