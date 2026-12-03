package scheduler

import (
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bledom-controller/internal/core"

	"github.com/robfig/cron/v3"
)

// ScheduleEntry defines the structure for a saved schedule.
type ScheduleEntry struct {
	Spec    string `json:"spec"`
	Command string `json:"command"`
	Enabled bool   `json:"enabled"`
	LastRun string `json:"last_run,omitempty"`
}

// ScheduleView defines the structure sent to the UI.
type ScheduleView struct {
	Spec    string `json:"spec"`
	Command string `json:"command"`
	Enabled bool   `json:"enabled"`
	LastRun string `json:"last_run,omitempty"`
	NextRun string `json:"next_run,omitempty"`
}

type scheduleFileEntry struct {
	Spec    string `json:"spec"`
	Command string `json:"command"`
	Enabled *bool  `json:"enabled,omitempty"`
	LastRun string `json:"last_run,omitempty"`
}

// Scheduler manages all cron-related tasks.
type Scheduler struct {
	cron           *cron.Cron
	store          map[cron.EntryID]ScheduleEntry
	commandChannel core.CommandChannel
	mu             sync.RWMutex
	schedulesFile  string
	onChange       func()
	onError        func(error)
	jobs           map[cron.EntryID]cron.EntryID
	nextID         cron.EntryID
}

// NewScheduler creates and loads a scheduler.
func NewScheduler(cmdChan core.CommandChannel, schedulesFile string) *Scheduler {
	s := &Scheduler{
		cron:           cron.New(),
		jobs:           make(map[cron.EntryID]cron.EntryID),
		store:          make(map[cron.EntryID]ScheduleEntry),
		commandChannel: cmdChan,
		schedulesFile:  schedulesFile,
	}
	s.load()
	return s
}

// SetOnChange registers a callback invoked when schedules change.
func (s *Scheduler) SetOnChange(fn func()) {
	s.onChange = fn
}

// SetOnError reports persistence failures during automatic runs.
func (s *Scheduler) SetOnError(fn func(error)) { s.onError = fn }

// Start begins the cron job ticker.
func (s *Scheduler) Start() {
	s.cron.Start()
	log.Println("Cron scheduler started.")
}

// Stop halts the cron job ticker.
func (s *Scheduler) Stop() {
	s.cron.Stop()
	log.Println("Cron scheduler stopped.")
}

// change persists the candidate state before exposing it to cron or clients.
func (s *Scheduler) change(edit func(map[cron.EntryID]ScheduleEntry) error) error {
	s.mu.Lock()
	next := maps.Clone(s.store)
	if err := edit(next); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := s.save(next); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("save schedules: %w", err)
	}
	for id, old := range s.store {
		if entry, ok := next[id]; !ok || entry.Spec != old.Spec {
			s.cron.Remove(s.jobs[id])
			delete(s.jobs, id)
		}
	}
	s.store = next
	for id, entry := range next {
		if _, ok := s.jobs[id]; !ok {
			s.install(id, entry)
		}
	}
	s.mu.Unlock()
	s.notifyChange()
	return nil
}

func (s *Scheduler) Add(spec, command string) error {
	if err := validate(spec, command); err != nil {
		return err
	}
	return s.change(func(next map[cron.EntryID]ScheduleEntry) error {
		s.nextID++
		next[s.nextID] = ScheduleEntry{Spec: spec, Command: command, Enabled: true}
		return nil
	})
}

func (s *Scheduler) Update(id int, spec, command string) error {
	if err := validate(spec, command); err != nil {
		return err
	}
	return s.change(func(next map[cron.EntryID]ScheduleEntry) error {
		key := cron.EntryID(id)
		old, ok := next[key]
		if !ok {
			return fmt.Errorf("unknown schedule %d", id)
		}
		next[key] = ScheduleEntry{Spec: spec, Command: command, Enabled: old.Enabled}
		return nil
	})
}

func (s *Scheduler) Remove(id int) error {
	return s.change(func(next map[cron.EntryID]ScheduleEntry) error {
		key := cron.EntryID(id)
		if _, ok := next[key]; !ok {
			return fmt.Errorf("unknown schedule %d", id)
		}
		delete(next, key)
		return nil
	})
}

func (s *Scheduler) SetEnabled(id int, enabled bool) error {
	return s.change(func(next map[cron.EntryID]ScheduleEntry) error {
		key := cron.EntryID(id)
		entry, ok := next[key]
		if !ok {
			return fmt.Errorf("unknown schedule %d", id)
		}
		if enabled {
			if _, err := parseCommand(entry.Command); err != nil {
				return err
			}
		}
		entry.Enabled = enabled
		next[key] = entry
		return nil
	})
}

func (s *Scheduler) SetAllEnabled(enabled bool) error {
	return s.change(func(next map[cron.EntryID]ScheduleEntry) error {
		for id, entry := range next {
			if enabled {
				if _, err := parseCommand(entry.Command); err != nil {
					return err
				}
			}
			entry.Enabled = enabled
			next[id] = entry
		}
		return nil
	})
}

// GetAll returns a copy of the current schedules in a thread-safe way.
func (s *Scheduler) GetAll() map[cron.EntryID]ScheduleView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	newMap := make(map[cron.EntryID]ScheduleView)
	for id, entry := range s.store {
		view := ScheduleView{
			Spec:    entry.Spec,
			Command: entry.Command,
			Enabled: entry.Enabled,
			LastRun: entry.LastRun,
		}
		if entry.Enabled {
			cronEntry := s.cron.Entry(s.jobs[id])
			if !cronEntry.Next.IsZero() {
				view.NextRun = cronEntry.Next.Local().Format(time.RFC3339)
			}
		}
		newMap[id] = view
	}
	return newMap
}

func parseCommand(command string) (core.Command, error) {
	parts := strings.Fields(command)
	if len(parts) == 2 && parts[0] == "power" && (parts[1] == "on" || parts[1] == "off") {
		return core.Command{Type: core.CmdSetPower, Payload: map[string]any{"isOn": parts[1] == "on"}}, nil
	}
	if len(parts) > 1 && parts[0] == "pattern" {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(command), "pattern"))
		if filepath.Base(name) == name && strings.HasSuffix(name, ".lua") && name != ".lua" && !strings.Contains(name, "..") {
			return core.Command{Type: core.CmdRunPattern, Payload: map[string]any{"name": name}}, nil
		}
	}
	return core.Command{}, fmt.Errorf("use power on, power off, or pattern <filename.lua>")
}

func validate(spec, command string) error {
	if _, err := cron.ParseStandard(spec); err != nil {
		return err
	}
	_, err := parseCommand(command)
	return err
}

// RunNow returns the command for the agent to dispatch on its current goroutine.
func (s *Scheduler) RunNow(id int) (core.Command, error) {
	return s.prepareRun(cron.EntryID(id), true)
}

func (s *Scheduler) prepareRun(id cron.EntryID, force bool) (core.Command, error) {
	var cmd core.Command
	s.mu.Lock()
	entry, ok := s.store[id]
	if !ok || (!force && !entry.Enabled) {
		s.mu.Unlock()
		if force {
			return cmd, fmt.Errorf("unknown schedule %d", id)
		}
		return cmd, nil
	}
	cmd, err := parseCommand(entry.Command)
	if err != nil {
		s.mu.Unlock()
		return core.Command{}, err
	}
	next := maps.Clone(s.store)
	entry.LastRun = time.Now().Format(time.RFC3339)
	next[id] = entry
	if err := s.save(next); err != nil {
		s.mu.Unlock()
		return cmd, fmt.Errorf("schedule %d dispatched, saving last run failed: %w", id, err)
	}
	s.store = next
	s.mu.Unlock()
	s.notifyChange()
	return cmd, nil
}

func (s *Scheduler) save(entries map[cron.EntryID]ScheduleEntry) error {
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.schedulesFile), ".schedules-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.schedulesFile)
}

func (s *Scheduler) load() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.schedulesFile); os.IsNotExist(err) {
		return
	}
	data, err := os.ReadFile(s.schedulesFile)
	if err != nil {
		log.Printf("Error reading schedule file: %v", err)
		return
	}

	tempStore := make(map[cron.EntryID]scheduleFileEntry)
	if err := json.Unmarshal(data, &tempStore); err != nil {
		log.Printf("Error unmarshalling schedule file: %v", err)
		return
	}

	log.Printf("Loading %d schedules from file '%s'...", len(tempStore), s.schedulesFile)
	for id, entry := range tempStore {
		if id > s.nextID {
			s.nextID = id
		}
		jobEntry := entry
		enabled := true
		if jobEntry.Enabled != nil {
			enabled = *jobEntry.Enabled
		}
		storeEntry := ScheduleEntry{
			Spec:    jobEntry.Spec,
			Command: jobEntry.Command,
			Enabled: enabled,
			LastRun: jobEntry.LastRun,
		}
		if _, err := cron.ParseStandard(storeEntry.Spec); err != nil {
			log.Printf("Error re-adding schedule from file: %v", err)
			continue
		}
		if _, err := parseCommand(storeEntry.Command); err != nil {
			log.Printf("Pausing schedule %d: %v", id, err)
			storeEntry.Enabled = false
		}
		s.store[id] = storeEntry
		s.install(id, storeEntry)
	}
}

// All entries are validated before reaching install.
func (s *Scheduler) install(id cron.EntryID, entry ScheduleEntry) {
	schedule, _ := cron.ParseStandard(entry.Spec)
	s.jobs[id] = s.cron.Schedule(schedule, cron.FuncJob(func() {
		cmd, err := s.prepareRun(id, false)
		if err != nil {
			log.Printf("Schedule %d: %v", id, err)
			if s.onError != nil {
				s.onError(err)
			}
		}
		if cmd.Type != "" {
			s.commandChannel <- cmd
		}
	}))
}

func (s *Scheduler) notifyChange() {
	if s.onChange != nil {
		s.onChange()
	}
}
