// Package lua provides a Lua scripting engine for controlling BLE devices.
package lua

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bledom-controller/internal/ble"
	"bledom-controller/internal/core"

	lua "github.com/yuin/gopher-lua"
)

// engineCmd represents a command sent to the Lua engine.
type engineCmd struct {
	name string
	code string
}

// Engine manages the Lua scripting environment using a single worker goroutine
// to ensure only one pattern runs at a time.
type Engine struct {
	bleController *ble.Controller
	patternsDir   string
	eventBus      *core.EventBus

	cmdChan  chan engineCmd
	stopChan chan struct{}
}

// NewEngine creates a new Lua engine and starts its background worker.
func NewEngine(bleController *ble.Controller, patternsDir string, eb *core.EventBus) *Engine {
	e := &Engine{
		bleController: bleController,
		patternsDir:   patternsDir,
		eventBus:      eb,
		cmdChan:       make(chan engineCmd, 10),
		stopChan:      make(chan struct{}, 1),
	}

	go e.runLoop()

	return e
}

// runLoop is the main worker loop that processes engine commands sequentially.
func (e *Engine) runLoop() {
	var currentCancel context.CancelFunc
	var scriptDone chan struct{}

	cancelCurrent := func() {
		if currentCancel == nil {
			return
		}
		currentCancel()
		select {
		case <-scriptDone:
		case <-time.After(2 * time.Second):
			log.Println("[Lua] Timeout waiting for script to stop")
		}
		currentCancel = nil
		scriptDone = nil
	}

	for {
		for {
			select {
			case <-e.stopChan:
				cancelCurrent()
				continue
			default:
			}
			break
		}

		select {
		case <-e.stopChan:
			cancelCurrent()
			continue
		case cmd, ok := <-e.cmdChan:
			if !ok {
				cancelCurrent()
				return
			}

			cancelCurrent()

			ctx, cancel := context.WithCancel(context.Background())
			currentCancel = cancel
			scriptDone = make(chan struct{})

			go e.executeString(cmd.name, cmd.code, ctx, scriptDone)
		}
	}
}

// StopCurrentPattern stops the currently running script if any.
func (e *Engine) StopCurrentPattern() {
	select {
	case e.stopChan <- struct{}{}:
	default:
		// Stop already queued; nothing else to do.
	}
}

// RunPattern prepares and sends a command to execute a Lua script from a file.
func (e *Engine) RunPattern(name string) {
	code, err := e.GetPatternCode(name)
	if err != nil {
		log.Printf("[Lua] Could not read pattern for '%s': %v", name, err)
		return
	}

	e.cmdChan <- engineCmd{
		name: name,
		code: code,
	}
}

// ExecuteString prepares and sends a command to execute a one-off Lua command string.
func (e *Engine) ExecuteString(code string) {
	e.cmdChan <- engineCmd{
		name: "single line command",
		code: code,
	}
}

// sanitizeFilename checks for directory traversal and ensures a valid .lua extension.
func sanitizeFilename(name string) (string, error) {
	if !strings.HasSuffix(name, ".lua") {
		return "", fmt.Errorf("filename must end with .lua")
	}
	cleanName := filepath.Base(name)
	if cleanName != name || cleanName == "" || cleanName == ".lua" || strings.Contains(cleanName, "..") {
		return "", fmt.Errorf("invalid filename")
	}
	return cleanName, nil
}

// GetPatternPath returns the safe, absolute path to a pattern file within the engine's configured directory.
func (e *Engine) GetPatternPath(name string) (string, error) {
	cleanName, err := sanitizeFilename(name)
	if err != nil {
		return "", err
	}
	// Ensure the base directory exists
	if _, err := os.Stat(e.patternsDir); os.IsNotExist(err) {
		log.Printf("[Lua] Creating patterns directory: %s", e.patternsDir)
		if err := os.MkdirAll(e.patternsDir, 0755); err != nil {
			return "", fmt.Errorf("failed to create patterns directory: %w", err)
		}
	}
	return filepath.Join(e.patternsDir, cleanName), nil
}

// GetPatternCode reads and returns the source code of a pattern file.
func (e *Engine) GetPatternCode(name string) (string, error) {
	path, err := e.GetPatternPath(name)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(e.patternsDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	content, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		return "", err
	}
	return string(content), nil
}

// SavePatternCode writes the provided Lua source code to a pattern file.
func (e *Engine) SavePatternCode(name, code string) error {
	path, err := e.GetPatternPath(name)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(e.patternsDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(filepath.Base(path), []byte(code), 0644)
}

// DeletePattern removes a pattern file by name.
func (e *Engine) DeletePattern(name string) error {
	path, err := e.GetPatternPath(name)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// GetPatternList scans the patterns directory and returns a list of available .lua files.
func (e *Engine) GetPatternList() ([]string, error) {
	var patterns []string
	files, err := os.ReadDir(e.patternsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return patterns, nil
		}
		return nil, err
	}
	for _, file := range files {
		if !file.IsDir() && filepath.Ext(file.Name()) == ".lua" {
			patterns = append(patterns, file.Name())
		}
	}
	return patterns, nil
}

// executeString is an internal wrapper to run a Lua code string within the worker's context.
func (e *Engine) executeString(name, code string, ctx context.Context, done chan struct{}) {
	defer close(done)
	log.Printf("[Lua] Starting pattern '%s'...", name)
	if e.eventBus != nil {
		e.eventBus.Publish(core.Event{
			Type: core.PatternChangedEvent,
			Payload: map[string]interface{}{
				"running": name,
			},
		})
	}

	defer func() {
		log.Printf("[Lua] Pattern '%s' finished.", name)
		if e.eventBus != nil {
			e.eventBus.Publish(core.Event{
				Type: core.PatternChangedEvent,
				Payload: map[string]interface{}{
					"running": "",
				},
			})
		}
	}()

	L := newPatternState()
	defer L.Close()
	L.SetContext(ctx)
	e.registerGoFunctions(L, ctx)

	if err := L.DoString(code); err != nil {
		if ctx.Err() == context.Canceled {
			log.Printf("[Lua] Pattern '%s' execution was canceled.", name)
		} else {
			log.Printf("[Lua] Error executing pattern '%s': %v", name, err)
		}
	}
}

// Keep the bundled patterns' time and date helpers while limiting the script environment.
func newPatternState() *lua.LState {
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	for _, open := range []lua.LGFunction{lua.OpenBase, lua.OpenMath, lua.OpenTable, lua.OpenString, lua.OpenOs} {
		L.Push(L.NewFunction(open))
		L.Call(0, 0)
	}
	for _, name := range []string{"dofile", "loadfile", "load", "loadstring", "require", "module", "getfenv", "setfenv", "_printregs"} {
		L.SetGlobal(name, lua.LNil)
	}
	osLib := L.GetGlobal("os").(*lua.LTable)
	// Prune the original table as it is also referenced by the Lua registry.
	var remove []lua.LValue
	osLib.ForEach(func(key, value lua.LValue) {
		if key.String() != "date" && key.String() != "time" {
			remove = append(remove, key)
		}
	})
	for _, key := range remove {
		osLib.RawSet(key, lua.LNil)
	}
	return L
}
