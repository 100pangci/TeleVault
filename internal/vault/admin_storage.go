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
		// A Telegram approval can start and expire between regular probes.
		select {
		case <-m.ctx.Done():
			return
		case <-m.storageChanged:
		case <-time.After(5 * time.Second):
		}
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
	ServerNowMS  int64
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
		// A cancelled batch and a newer confirmation can coexist on one target.
		rows, e := s.q.Query(`SELECT h.run,count(*),sum(f.size) FROM archive_holds h
			JOIN jobs j ON j.id=h.job JOIN files f ON f.job=h.job
			WHERE j.backend=? AND f.receipt IS NULL GROUP BY h.run ORDER BY h.run`, t.Name)
		if e != nil {
			return v, e
		}
		for rows.Next() {
			c := confirmation{Target: t.Name, Path: t.Path, State: "cancelled", Free: st.Free}
			if e = rows.Scan(&c.ID, &c.Count, &c.Bytes); e != nil {
				rows.Close()
				return v, e
			}
			c.ID = holdPrefix + c.ID
			v.Requests = append(v.Requests, c)
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return v, e
		}
		if t.Strategy != "mount_confirm" {
			continue
		}
		c, e := s.request(t.Name)
		missing := errors.Is(e, sql.ErrNoRows)
		if e != nil && !missing {
			return v, e
		}
		active := confirmation{Target: t.Name, Path: t.Path, State: "waiting", Free: st.Free}
		e = s.q.QueryRow(`SELECT r.id,count(*),sum(m.size) FROM archive_runs r
			JOIN (`+remainingRunFiles+`) m ON m.run=r.id WHERE r.target=? AND r.finished=0 GROUP BY r.id`, t.Name).
			Scan(&active.ID, &active.Count, &active.Bytes)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return v, e
		}
		if missing && active.ID == "" {
			continue
		}
		b, e := s.pending(t.Name)
		if e != nil {
			return v, e
		}
		switch c.State {
		case awaitingWeb:
			c.State, c.UndoPending = "approved", "web"
		case awaitingTelegram:
			c.State, c.UndoPending = "approved", "telegram"
		}
		valid := !missing && st.Identity == c.identity && (c.State == "declined" || c.manifest == b.hash())
		if active.ID != "" {
			if !valid && c.State == "approved" && (c.UndoPending != "" || c.UndoUntilMS > time.Now().UnixMilli()) {
				// Show only the approved members if another download just arrived.
				active.ID, active.RunID, active.State = c.ID, active.ID, c.State
				active.UndoPending, active.UndoUntilMS = c.UndoPending, c.UndoUntilMS
				v.Requests = append(v.Requests, active)
			} else if valid && c.State == "approved" {
				c.RunID = active.ID
			} else {
				// Never attach the old run's cancel button to a newer request.
				active.RunID = active.ID
				v.Requests = append(v.Requests, active)
			}
		}
		if valid {
			c.Path, c.Count, c.Bytes, c.Free = t.Path, len(b), b.size(), st.Free
			v.Requests = append(v.Requests, c)
		}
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
	v.ServerNowMS = time.Now().UnixMilli()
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
