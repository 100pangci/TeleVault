package vault

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"televault/internal/storage"
	"time"
)

// Mount probes can block independently of the network monitor. Discard a
// report if an administrator changed storage while the probe was running.
func (m *management) observeStorage() {
	for m.ctx.Err() == nil {
		m.mu.Lock()
		s, revision := m.s, m.storageRevision
		m.mu.Unlock()
		report, e := s.storageView()
		m.mu.Lock()
		if e == nil && s == m.s && revision == m.storageRevision {
			old, _ := m.info["Storage"].(storageReport)
			for _, t := range report.Targets {
				st := report.Status[t.Name]
				prev, ok := old.Status[t.Name]
				code := storageEvent(t, st)
				if !ok || code != storageEvent(t, prev) {
					m.eventsLog.limited(code, "")
				}
			}
			m.info["Storage"] = report
		}
		m.mu.Unlock()
		wait(m.ctx, 5*time.Second)
	}
}

func storageEvent(t storage.Target, st storage.Status) string {
	if st.Ready {
		return "storage_ready"
	}
	if t.Strategy != "direct" && st.FSType == "" {
		return "storage_unmounted"
	}
	if t.Device != "" && st.Device != "" && st.Device != t.Device {
		return "storage_device"
	}
	if t.FSType != "" && st.FSType != "" && st.FSType != t.FSType {
		return "storage_filesystem"
	}
	if st.Identity != "" && st.Free < t.MinFree {
		return "storage_space"
	}
	return "storage_unavailable"
}

type archiveFile struct {
	Target, Name, State string
	Error               ErrorCode `json:",omitempty"`
	Size, Updated       int64
}
type storageReport struct {
	Targets      []storage.Target
	Status       map[string]storage.Status
	Requests     []confirmation
	Files        []archiveFile
	MinFreeExact map[string]string
}

func (s *service) storageView() (storageReport, error) {
	v := storageReport{Status: map[string]storage.Status{}, Requests: []confirmation{}, Files: []archiveFile{}}
	ts, e := s.targets()
	if e != nil {
		return v, e
	}
	v.Targets = ts
	v.MinFreeExact = make(map[string]string, len(ts))
	for _, t := range ts {
		v.MinFreeExact[t.Name] = strconv.FormatInt(t.MinFree, 10)
		st := s.probe(t)
		v.Status[t.Name] = st
		c, e := s.request(t.Name)
		missing := errors.Is(e, sql.ErrNoRows)
		if e != nil && !missing {
			return v, e
		}
		if t.Strategy != "mount_confirm" && c.State != "cancelled" {
			continue
		}
		var run string
		e = s.q.QueryRow(`SELECT id FROM archive_runs WHERE target=? AND finished=0
			AND EXISTS(SELECT 1 FROM archive_run_files f JOIN jobs j ON j.id=f.job WHERE f.run=archive_runs.id AND j.state<>'COMPLETED')`, t.Name).Scan(&run)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return v, e
		}
		if missing && run == "" {
			continue
		}
		b, e := s.pending(t.Name)
		if e != nil {
			return v, e
		}
		if missing || (c.State != "cancelled" && (st.Identity != c.identity || (c.State != "declined" && c.manifest != b.hash()))) {
			if run == "" {
				continue
			}
			// A mount/manifest change can invalidate the current grant but
			// must not hide the cancel control for the unfinished run.
			c = confirmation{ID: run, Target: t.Name, State: "waiting"}
		}
		c.RunID = run
		c.Path, c.Count, c.Bytes, c.Free = t.Path, len(b), b.size(), st.Free
		v.Requests = append(v.Requests, c)
	}
	rows, e := s.q.Query(`SELECT backend,name,size,CASE WHEN receipt IS NOT NULL THEN 'COMPLETED' ELSE state END,CASE WHEN receipt IS NOT NULL THEN '' ELSE error END,updated FROM files JOIN jobs ON job=jobs.id WHERE state IN ('STAGED','WAITING_FOR_VOLUME','ARCHIVING','COMPLETED') ORDER BY receipt IS NOT NULL,updated DESC,job,name LIMIT 500`)
	if e != nil {
		return v, e
	}
	defer rows.Close()
	for rows.Next() {
		var f archiveFile
		if e = rows.Scan(&f.Target, &f.Name, &f.Size, &f.State, &f.Error, &f.Updated); e != nil {
			return v, e
		}
		v.Files = append(v.Files, f)
	}
	return v, rows.Err()
}
func (s *service) storageAction(ctx context.Context, op string, in input) (storageReport, error) {
	if s.q.DB == nil {
		return storageReport{}, errStorage
	}
	var err error
	switch op {
	case "storage":
	case "storage_save":
		err = s.saveTargets(in.Targets)
	default:
		err = s.decide(ctx, op, in.ID)
	}
	if err != nil {
		return storageReport{}, err
	}
	return s.storageView()
}
