import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const root = new URL("../", import.meta.url);
const read = (path) => readFile(new URL(path, root), "utf8");

const [readme, readmeFr, features, architecture, index, api, benchmarkGuide, notice, licensing, gitignore] = await Promise.all([
  read("README.md"),
  read("README_FR.md"),
  read("docs/FEATURES.md"),
  read("docs/ARCHITECTURE.md"),
  read("docs/INDEX.md"),
  read("docs/API_REFERENCES.md"),
  read("benchmarks/README.md"),
  read("NOTICE.md"),
  read("docs/LICENSING.md"),
  read(".gitignore"),
]);

test("public documentation uses the implemented CBA model (eight base signals, four selection adjustments)", () => {
  const publicDocs = [readme, readmeFr, features, architecture, index];
  for (const doc of publicDocs) {
    assert.doesNotMatch(doc, /6(?:-Dimensional| dimensions? de scoring| scoring dimensions)/i);
  }

  assert.match(readme, /S\(m \| S\) = ρ × δ × η × q × β × \(1−σ\(S\)\) × τ\(S\) × χ\(S\) × υ\(S\)/);
  assert.match(readmeFr, /S\(m \| S\) = ρ × δ × η × q × β × \(1−σ\(S\)\) × τ\(S\) × χ\(S\) × υ\(S\)/);
  assert.match(architecture, /S\(m\) = ρ × δ × η × q × β × \(1-σ\) × τ × χ × υ/);
  assert.match(features, /Eight-Base-Signal Scoring/);
  assert.match(features, /Overlap, Causal, Session, Diversity/);
  assert.doesNotMatch(readme, /eight core signals/);
  assert.doesNotMatch(readmeFr, /huit signaux centraux/);
  assert.doesNotMatch(architecture, /eight core signals/);
  assert.doesNotMatch(index, /eight core signals/);
  for (const doc of [readme, readmeFr, features, architecture, api]) {
    assert.doesNotMatch(doc, /O\(n\s*log\s*n\)|O\(n²\)|O\(n\^2\)|approximation guarantees|approximation déterministe|deterministic approximation/i);
  }
});

test("public docs match recall budgets, embedding limits, and tool profiles", () => {
  assert.match(readme, /1\.3 × whitespace_words, Unicode_characters \/ 3\.5/);
  assert.match(readmeFr, /1,3 × mots séparés par des espaces, caractères Unicode \/ 3,5/);
  assert.match(api, /"budget_unit": "estimated_tokens"/);
  assert.doesNotMatch(api, /rendered units/);
  assert.match(features, /default MiniLM is English-focused/);
  assert.match(readme, /mcp\.tool_profile: full/);
  assert.match(readme, /`minimal` to advertise only the 14 `mira_\*` tools/);
  assert.match(benchmarkGuide, /mira-benchmark evaluate/);
  assert.match(benchmarkGuide, /supports `full`, `all`, and an individual/);
  assert.match(benchmarkGuide, /each of the nine\s+single-factor ablations/);
  assert.match(benchmarkGuide, /paired bootstrap/);
  assert.match(benchmarkGuide, /process memory/);
  assert.doesNotMatch(benchmarkGuide, /does not yet contain a LoCoMo or LongMemEval runner/);
  assert.match(benchmarkGuide, /CC BY-NC 4\.0/);
  assert.match(readme, /shared memory-store use case redacts recognized secret patterns/);
  assert.match(readme, /Encryption is opt-in/);
});

test("licensing language distinguishes source availability from OSI open source", () => {
  assert.match(readme, /source-available/i);
  assert.match(readmeFr, /code source de MIRA est disponible/i);
  assert.match(notice, /PolyForm Noncommercial 1\.0\.0/);
  assert.match(licensing, /future(?: MIRA)? versions|versions futures/i);
  assert.match(notice, /OSI Open Source|pas.*open source.*OSI/i);
  assert.match(index, /LICENSING\.md/);
});

test("local worktree and Codex caches cannot enter a commit", () => {
  assert.match(gitignore, /^\.codex-gocache\/$/m);
  assert.match(gitignore, /^\.codex-tmp\/$/m);
  assert.match(gitignore, /^\.worktrees\/$/m);
});
