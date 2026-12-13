// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Binary precompile regenerates the platforms' precompiled seccomp-bpf
// programs (*_precompiled.go) for the architecture it runs on.
//
// Upstream generates these files with Bazel for each target architecture, but
// the go branch carries only the amd64 output, whose programs cannot be
// rendered on arm64 (the sentry panics when starting a sandbox). Run from the
// repository root: go run ./patched/precompile
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"gvisor.dev/gvisor/pkg/seccomp/precompiledseccomp"
	"gvisor.dev/gvisor/pkg/sentry/platform/kvm/mmapfilter"
	ptracestubfilter "gvisor.dev/gvisor/pkg/sentry/platform/ptrace/stubfilter"
	systrapstubfilter "gvisor.dev/gvisor/pkg/sentry/platform/systrap/stubfilter"
)

const header = `// Copyright 2023 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

`

func render(pkg string, programs []precompiledseccomp.Program) string {
	sort.Slice(programs, func(i, j int) bool { return programs[i].Name < programs[j].Name })
	var sb strings.Builder
	sb.WriteString(header)
	fmt.Fprintf(&sb, "package %s\n\n", pkg)
	sb.WriteString("import (\n\t\"gvisor.dev/gvisor/pkg/seccomp/precompiledseccomp\"\n)\n\n")
	sb.WriteString("var (\n")
	sb.WriteString("\t// precompiledProgramNames is the sorted list of all precompiled program\n")
	sb.WriteString("\t// names. It is populated at generation time and used by `ListPrecompiled`.\n")
	sb.WriteString("\tprecompiledProgramNames = []string{\n")
	for _, p := range programs {
		fmt.Fprintf(&sb, "\t%q,\n", p.Name)
	}
	sb.WriteString("\t}\n)\n\n")
	sb.WriteString("// PrecompilationDisabledAtBuildTime is a constant that is used to\n")
	sb.WriteString("// indicate that precompilation was disabled at build time.\n")
	sb.WriteString("const PrecompilationDisabledAtBuildTime = false\n\n")
	sb.WriteString("// GetPrecompiled returns the precompiled program for the given name,\n")
	sb.WriteString("// and whether that program name exists.\n")
	sb.WriteString("func GetPrecompiled(programName string) (precompiledseccomp.Program, bool) {\n")
	sb.WriteString("\tswitch programName {\n")
	for _, p := range programs {
		fmt.Fprintf(&sb, "\tcase %q:\n", p.Name)
		fmt.Fprintf(&sb, "\t\treturn %s, true\n", p.Expr("\t\t\t", "precompiledseccomp"))
	}
	sb.WriteString("\t}\n")
	sb.WriteString("\treturn precompiledseccomp.Program{}, false\n")
	sb.WriteString("}\n\n")
	sb.WriteString("// ListPrecompiled returns a list of all registered program names.\n")
	sb.WriteString("func ListPrecompiled() []string {\n")
	sb.WriteString("\treturn append([]string(nil), precompiledProgramNames...)\n")
	sb.WriteString("}\n\n")
	return sb.String()
}

func main() {
	for _, t := range []struct {
		path, pkg string
		programs  func() ([]precompiledseccomp.Program, error)
	}{
		{"pkg/sentry/platform/systrap/stubfilter_precompiled.go", "systrap", systrapstubfilter.PrecompiledPrograms},
		{"pkg/sentry/platform/ptrace/stubfilter_precompiled.go", "ptrace", ptracestubfilter.PrecompiledPrograms},
		{"pkg/sentry/platform/kvm/mmapfilter_precompiled.go", "kvm", mmapfilter.PrecompiledPrograms},
	} {
		programs, err := t.programs()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", t.path, err)
			os.Exit(1)
		}
		if err := os.WriteFile(t.path, []byte(render(t.pkg, programs)), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", t.path, err)
			os.Exit(1)
		}
	}
}
