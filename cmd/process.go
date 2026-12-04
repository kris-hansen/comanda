package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/kris-hansen/comanda/utils/config"
	"github.com/kris-hansen/comanda/utils/processor"
	"github.com/kris-hansen/comanda/utils/tui"
)

// Runtime directory flag
var runtimeDir string

// Variable substitution flags
var varsFlags []string

// Stream log file for real-time monitoring
var streamLogFile string

// Live TUI dashboard mode
var processLive bool

var processCmd = &cobra.Command{
	Use:   "process <workflow.yaml> [additional workflows...]",
	Short: "Execute one or more workflow files",
	Long: `Execute one or more Comanda workflow files. Each workflow defines a pipeline
of steps that process input through configured LLM models.

Input can be provided via:
  - File paths specified in the workflow
  - STDIN (pipe data into a workflow)
  - Previous step outputs (chained workflows)`,
	Example: `  # Run a single workflow
  comanda process summarize.yaml

  # Run multiple workflows in sequence
  comanda process extract.yaml transform.yaml

  # Pipe input to a workflow
  echo "Analyze this text" | comanda process analyze.yaml

  # Use a runtime directory for file operations
  comanda process workflow.yaml --runtime-dir ./data

  # Use variable substitution
  comanda process workflow.yaml --vars filename=/path/to/file.txt

  # Map STDIN to a variable
  cat data.txt | comanda process workflow.yaml --vars data=STDIN

  # Monitor long-running agentic loops in real-time
  comanda process agentic.yaml --stream-log /tmp/progress.log
  # In another terminal: tail -f /tmp/progress.log`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Handle live TUI mode
		if processLive {
			return runLiveProcess(args)
		}

		// The environment configuration is already loaded in rootCmd's PersistentPreRunE
		// and available in the package-level envConfig variable

		if verbose {
			log.Println("[DEBUG] Using centralized environment configuration")
		}

		var stdinData string
		stdinRead := false
		var failures []error

		for _, file := range args {
			log.Printf("\nProcessing workflow file: %s\n", file)

			// Read YAML file
			if verbose {
				log.Printf("[DEBUG] Reading YAML file: %s\n", file)
			}
			yamlFile, err := os.ReadFile(file)
			if err != nil {
				failures = append(failures, fmt.Errorf("reading YAML file %s: %w", file, err))
				continue
			}

			// Unmarshal YAML into the DSLConfig struct, which will use the custom unmarshaler
			var dslConfig processor.DSLConfig
			err = yaml.Unmarshal(yamlFile, &dslConfig)
			if err != nil {
				failures = append(failures, fmt.Errorf("parsing YAML file %s: %w", file, err))
				continue
			}

			// Read the stream once, only when a workflow actually consumes it.
			if !stdinRead && processUsesStdin(&dslConfig, varsFlags) {
				var err error
				stdinData, err = readProcessStdin()
				if err != nil {
					return errors.Join(errors.Join(failures...), err)
				}
				stdinRead = true
			}

			// Check if workflow uses .comanda paths and prompt for creation if needed
			if err := ensureComandaDirIfNeeded(&dslConfig); err != nil {
				failures = append(failures, fmt.Errorf("preparing workflow file %s: %w", file, err))
				continue
			}

			// Create processor
			if verbose {
				log.Printf("[DEBUG] Creating processor for %s\n", file)
			}
			// Create basic server config for CLI processing
			serverConfig := &config.ServerConfig{
				Enabled: false, // Disable server mode for CLI processing
			}

			effectiveRuntimeDir := resolveProcessRuntimeDir(runtimeDir)
			if effectiveRuntimeDir != "" {
				if verbose {
					log.Printf("[DEBUG] Using --runtime-dir: %s\n", effectiveRuntimeDir)
				}
			} else if verbose {
				log.Printf("[DEBUG] No --runtime-dir specified, resolving relative file paths from current working directory\n")
			}

			// Parse CLI variables
			cliVars := parseVarsFlags(varsFlags, stdinData)

			proc := processor.NewProcessor(&dslConfig, envConfig, serverConfig, verbose, effectiveRuntimeDir, cliVars)
			proc.SetWorkflowFile(file)

			// Set up stream logging if requested
			if streamLogFile != "" {
				if err := proc.SetStreamLog(streamLogFile); err != nil {
					log.Printf("Warning: Failed to set up stream log: %v\n", err)
				} else {
					log.Printf("Stream logging to: %s (use 'tail -f %s' to monitor)\n", streamLogFile, streamLogFile)
				}
				defer proc.CloseStreamLog()
			}

			// If we have STDIN data, set it as initial output
			if stdinData != "" {
				proc.SetLastOutput(stdinData)
			}

			// Print configuration summary before processing
			log.Printf("\nConfiguration:\n")

			// Print parallel steps if any
			for groupName, parallelSteps := range dslConfig.ParallelSteps {
				log.Printf("\nParallel Process Group: %s\n", groupName)
				for _, step := range parallelSteps {
					log.Printf("\n  Parallel Step: %s\n", step.Name)
					inputs := proc.NormalizeStringSlice(step.Config.Input)
					if len(inputs) > 0 && inputs[0] != "NA" {
						log.Printf("  - Input: %v\n", inputs)
					}
					log.Printf("  - Model: %v\n", proc.NormalizeStringSlice(step.Config.Model))

					// Display instructions for openai-responses type steps, otherwise display action
					if step.Config.Type == "openai-responses" && step.Config.Instructions != "" {
						log.Printf("  - Instructions: %v\n", step.Config.Instructions)
					} else {
						log.Printf("  - Action: %v\n", proc.NormalizeStringSlice(step.Config.Action))
					}

					log.Printf("  - Output: %v\n", proc.NormalizeStringSlice(step.Config.Output))

					// Display memory information if enabled
					if step.Config.Memory.Legacy {
						memoryPath := proc.GetMemoryFilePath()
						if memoryPath != "" {
							log.Printf("  - Memory: [Using %s]\n", memoryPath)
						} else {
							log.Printf("  - Memory: [ENABLED but no memory file configured]\n")
						}
					}

					nextActions := proc.NormalizeStringSlice(step.Config.NextAction)
					if len(nextActions) > 0 {
						log.Printf("  - Next Action: %v\n", nextActions)
					}
				}
			}

			// Print sequential steps
			for _, step := range dslConfig.Steps {
				log.Printf("\nStep: %s\n", step.Name)

				// Handle codebase-index steps specially
				isCodebaseIndex := step.Config.Type == "codebase-index" || step.Config.CodebaseIndex != nil
				if isCodebaseIndex && step.Config.CodebaseIndex != nil {
					ci := step.Config.CodebaseIndex
					log.Printf("- Type: codebase-index\n")
					log.Printf("- Root: %s\n", ci.Root)
					if ci.Output != nil {
						if ci.Output.Path != "" {
							log.Printf("- Output Path: %s\n", ci.Output.Path)
						}
						log.Printf("- Store: %s\n", ci.Output.Store)
						if ci.Output.Encrypt {
							log.Printf("- Encrypt: true\n")
						}
					}
					if ci.Expose != nil && ci.Expose.WorkflowVariable {
						log.Printf("- Expose: workflow variable\n")
					}
					if ci.MaxOutputKB > 0 {
						log.Printf("- Max Output: %d KB\n", ci.MaxOutputKB)
					}
					if ci.Enhance {
						if ci.EnhanceModel != "" {
							log.Printf("- Enhance: true (%s)\n", ci.EnhanceModel)
						} else {
							log.Printf("- Enhance: true (default_generation_model)\n")
						}
					}
				} else {
					// Standard step display
					inputs := proc.NormalizeStringSlice(step.Config.Input)
					if len(inputs) > 0 && inputs[0] != "NA" {
						log.Printf("- Input: %v\n", inputs)
					}
					log.Printf("- Model: %v\n", proc.NormalizeStringSlice(step.Config.Model))

					// Display instructions for openai-responses type steps, otherwise display action
					if step.Config.Type == "openai-responses" && step.Config.Instructions != "" {
						log.Printf("- Instructions: %v\n", step.Config.Instructions)
					} else {
						log.Printf("- Action: %v\n", proc.NormalizeStringSlice(step.Config.Action))
					}

					log.Printf("- Output: %v\n", proc.NormalizeStringSlice(step.Config.Output))
				}

				// Display memory information if enabled
				if step.Config.Memory.Legacy {
					memoryPath := proc.GetMemoryFilePath()
					if memoryPath != "" {
						log.Printf("- Memory: [Using %s]\n", memoryPath)
					} else {
						log.Printf("- Memory: [ENABLED but no memory file configured]\n")
					}
				}

				nextActions := proc.NormalizeStringSlice(step.Config.NextAction)
				if len(nextActions) > 0 {
					log.Printf("- Next Action: %v\n", nextActions)
				}
			}
			log.Printf("\n")

			// Run processor
			if err := proc.Process(); err != nil {
				failures = append(failures, fmt.Errorf("processing workflow file %s: %w", file, err))
				continue
			}
		}
		return errors.Join(failures...)
	},
}

func init() {
	rootCmd.AddCommand(processCmd)

	// Add runtime directory flag
	processCmd.Flags().StringVar(&runtimeDir, "runtime-dir", "", "Runtime directory for file operations (relative to data directory)")

	// Add variable substitution flag
	processCmd.Flags().StringArrayVar(&varsFlags, "vars", []string{}, "Variable substitution in format key=value (can be repeated, use STDIN as value to map stdin)")

	// Add stream log flag for real-time monitoring of long-running operations
	processCmd.Flags().StringVar(&streamLogFile, "stream-log", "", "Write real-time progress to file (use with tail -f for monitoring)")

	// Add live TUI dashboard mode
	processCmd.Flags().BoolVar(&processLive, "live", false, "Show live TUI dashboard with progress, resources, and activity")
}

// processUsesStdin identifies entry steps that can consume the initial
// stream; STDIN in later sequential steps refers to the previous output.
func processUsesStdin(dsl *processor.DSLConfig, flags []string) bool {
	for _, flag := range flags {
		if key, value, ok := strings.Cut(flag, "="); ok && key != "" && value == processor.InputSTDIN {
			return true
		}
	}
	usesStdin := func(step processor.Step) bool {
		inputs := normalizeInput(step.Config.Input)
		if len(inputs) != 1 {
			return false
		}
		input := inputs[0]
		if strings.HasPrefix(input, processor.InputSTDIN) {
			return true
		}
		if processor.IsToolInput(input) {
			_, uses, err := processor.ParseToolInput(input)
			return err == nil && uses
		}
		return false
	}
	for _, steps := range dsl.ParallelSteps {
		for _, step := range steps {
			if usesStdin(step) {
				return true
			}
		}
	}
	// Legacy loops are seeded with the CLI's initial input before sequential
	// steps run, even when their substeps don't explicitly name STDIN.
	return len(dsl.AgenticLoops) > 0 || (len(dsl.Steps) > 0 && usesStdin(dsl.Steps[0]))
}

func readProcessStdin() (string, error) {
	stat, err := os.Stdin.Stat()
	if err != nil {
		return "", fmt.Errorf("checking STDIN: %w", err)
	}
	if stat.Mode()&os.ModeCharDevice != 0 {
		return "", nil
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("reading STDIN: %w", err)
	}
	return string(data), nil
}

// parseVarsFlags parses the --vars flags into a map, handling STDIN as a special value
func parseVarsFlags(flags []string, stdinData string) map[string]string {
	vars := make(map[string]string)
	for _, f := range flags {
		if idx := strings.Index(f, "="); idx > 0 {
			key := f[:idx]
			value := f[idx+1:]
			if value == "STDIN" {
				vars[key] = stdinData
			} else {
				vars[key] = value
			}
		}
	}
	return vars
}

// runLiveProcess runs the workflow with a live TUI dashboard
func runLiveProcess(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("no workflow file specified")
	}

	workflowFile := args[0]
	workflowName := filepath.Base(workflowFile)

	// Create temp stream log file for monitoring
	tmpFile, err := os.CreateTemp("", "comanda-stream-*.log")
	if err != nil {
		return fmt.Errorf("failed to create temp stream log: %w", err)
	}
	tmpLogPath := tmpFile.Name()
	tmpFile.Close()
	defer os.Remove(tmpLogPath)

	// Create progress reporter
	reporter := tui.NewProgressReporter()
	defer reporter.Close()

	// Create log watcher
	watcher := tui.NewLogWatcher(tmpLogPath, reporter)

	// Try to extract model from workflow for better token estimation
	if model := extractModelFromWorkflow(workflowFile); model != "" {
		watcher.SetModel(model)
	}

	watcher.Start()
	defer watcher.Stop()

	// Set up debug output capture when debug/verbose mode is enabled
	var debugWriter *tui.DebugWriter
	var model *tui.DashboardModel
	var program *tea.Program

	if config.Debug || verbose {
		// Create debug writer to capture log output
		debugWriter = tui.NewDebugWriter(os.Stderr, 500)

		// Redirect log output to our debug writer
		log.SetOutput(debugWriter)
		defer log.SetOutput(os.Stderr) // Restore on exit

		// Create dashboard with debug panel
		model, program = tui.RunDashboardWithDebug(workflowName, reporter, debugWriter)
	} else {
		// Standard dashboard without debug panel
		model, program = tui.RunDashboard(workflowName, reporter)
	}
	_ = model // model available for future use

	// Run the processor in a goroutine
	processDone := make(chan error, 1)
	go func() {
		err := runWorkflowWithStreamLog(workflowFile, tmpLogPath, true) // true = disable spinner for TUI mode
		reporter.Complete(err)
		processDone <- err
	}()

	// Run the TUI (blocks until quit)
	if _, err := program.Run(); err != nil {
		log.Printf("Dashboard error: %v", err)
	}

	// Wait for processing to complete
	return <-processDone
}

// runWorkflowWithStreamLog runs a single workflow with stream logging
// If disableSpinner is true, the CLI spinner is disabled (for TUI mode)
func runWorkflowWithStreamLog(workflowFile, streamLogPath string, disableSpinner ...bool) error {
	// Read YAML file
	yamlFile, err := os.ReadFile(workflowFile)
	if err != nil {
		return err
	}

	// Unmarshal YAML
	var dslConfig processor.DSLConfig
	if err := yaml.Unmarshal(yamlFile, &dslConfig); err != nil {
		return err
	}

	// Create processor
	serverConfig := &config.ServerConfig{Enabled: false}
	cliVars := parseVarsFlags(varsFlags, "")

	effectiveRuntimeDir := resolveProcessRuntimeDir(runtimeDir)

	proc := processor.NewProcessor(&dslConfig, envConfig, serverConfig, verbose, effectiveRuntimeDir, cliVars)
	proc.SetWorkflowFile(workflowFile)

	// Disable spinner and progress display if requested (TUI mode handles progress display)
	if len(disableSpinner) > 0 && disableSpinner[0] {
		proc.DisableSpinner()
		proc.DisableProgressDisplay()
	}

	// Set up stream logging
	if err := proc.SetStreamLog(streamLogPath); err != nil {
		return err
	}
	defer proc.CloseStreamLog()

	// Run processor
	return proc.Process()
}

func resolveProcessRuntimeDir(flagValue string) string {
	if flagValue == "" {
		return ""
	}
	if absPath, err := filepath.Abs(flagValue); err == nil {
		return absPath
	}
	return flagValue
}

// ensureComandaDirIfNeeded checks if the workflow uses .comanda paths and
// prompts the user to create the directory if it doesn't exist.
func ensureComandaDirIfNeeded(dslConfig *processor.DSLConfig) error {
	// Check if .comanda already exists
	if _, err := os.Stat(".comanda"); err == nil {
		return nil // Already exists, nothing to do
	}

	// Check if workflow uses .comanda paths
	usesComanda := false

	// Check regular steps
	for _, step := range dslConfig.Steps {
		if workflowUsesComandaPath(step.Config) {
			usesComanda = true
			break
		}
	}

	// Check agentic loop steps
	if !usesComanda {
		for _, loopConfig := range dslConfig.Loops {
			for _, path := range loopConfig.AllowedPaths {
				if strings.Contains(path, ".comanda") {
					usesComanda = true
					break
				}
			}
			if usesComanda {
				break
			}
			for _, step := range loopConfig.Steps {
				if workflowUsesComandaPath(step.Config) {
					usesComanda = true
					break
				}
			}
			if usesComanda {
				break
			}
		}
	}

	if !usesComanda {
		return nil // Workflow doesn't use .comanda paths
	}

	// Keep the existing default of creating the directory, but only prompt
	// on a real terminal; a background pipe may never provide a response.
	response := "y"
	if term.IsTerminal(int(os.Stdin.Fd())) {
		log.Printf("\nThis workflow uses .comanda/ paths, but the directory doesn't exist.\n")
		log.Printf("Create .comanda/ directory? [Y/n]: ")
		if line, err := bufio.NewReader(os.Stdin).ReadString('\n'); err == nil {
			response = strings.TrimSpace(strings.ToLower(line))
		}
	}

	if response == "" || response == "y" || response == "yes" {
		if err := os.MkdirAll(".comanda", 0755); err != nil {
			return fmt.Errorf("failed to create .comanda directory: %w", err)
		}
		log.Printf("Created .comanda/ directory\n\n")
	} else {
		return fmt.Errorf("workflow requires .comanda/ directory - aborting")
	}

	return nil
}

// workflowUsesComandaPath checks if a step config references .comanda paths
func workflowUsesComandaPath(config processor.StepConfig) bool {
	// Check output
	if output, ok := config.Output.(string); ok {
		if strings.Contains(output, ".comanda") {
			return true
		}
	}

	// Check input
	if inputs := normalizeInput(config.Input); len(inputs) > 0 {
		for _, input := range inputs {
			if strings.Contains(input, ".comanda") {
				return true
			}
		}
	}

	return false
}

// normalizeInput converts input to string slice for checking
func normalizeInput(input interface{}) []string {
	if input == nil {
		return nil
	}
	switch v := input.(type) {
	case string:
		return []string{v}
	case []interface{}:
		result := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				result = append(result, s)
			}
		}
		return result
	case []string:
		return v
	}
	return nil
}

// extractModelFromWorkflow tries to find the model from the workflow YAML
func extractModelFromWorkflow(workflowFile string) string {
	yamlFile, err := os.ReadFile(workflowFile)
	if err != nil {
		return ""
	}

	var dslConfig processor.DSLConfig
	if err := yaml.Unmarshal(yamlFile, &dslConfig); err != nil {
		return ""
	}

	// Check each step for a model
	for _, step := range dslConfig.Steps {
		if step.Config.Model != nil {
			// Model can be string or []string
			switch m := step.Config.Model.(type) {
			case string:
				if m != "" {
					return m
				}
			case []interface{}:
				if len(m) > 0 {
					if s, ok := m[0].(string); ok && s != "" {
						return s
					}
				}
			}
		}

	}

	return ""
}
