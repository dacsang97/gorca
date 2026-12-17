// Replay upstream PTY captures and evaluate their observations in Node, outside the reference tree.
const fs = require('node:fs');
const { createRequire } = require('node:module');
const path = require('node:path');
const vm = require('node:vm');

const ref = path.resolve(process.argv[2]);
const requireFromOrca = createRequire(path.join(ref, 'package.json'));
const { Terminal } = requireFromOrca('@xterm/headless');
const { Unicode11Addon } = requireFromOrca('@xterm/addon-unicode11');
const root = path.resolve(process.argv[3]);
const api = vm.runInNewContext(`${fs.readFileSync(0, 'utf8')}\nOrcaTUI`, { TextEncoder, TextDecoder });

function timedCheckpoints(capture, timing) {
  if (!timing) return [];
  const { chunks, promptSentAtMs } = timing;
  let end = 0;
  const chunksWithOffsets = chunks.map(([at, length]) => ({ at, end: (end += length) }));
  if (end !== capture.length) throw new Error('Timing offsets do not cover the capture');
  // Replay both sides of recorded prompt submission, or the first and middle
  // paint of a startup-only capture. The final frame is always sampled separately.
  const targets = promptSentAtMs == null
    ? [['first-paint', chunksWithOffsets[0].at], ['startup', chunksWithOffsets.at(-1).at / 2]]
    : [['before-submit', promptSentAtMs], ['after-submit', promptSentAtMs + 1000]];
  return targets.map(([label, at]) => ({
    label, end: chunksWithOffsets.findLast((chunk) => chunk.at <= at)?.end ?? 0
  })).filter((frame, index, frames) =>
    frame.end > 0 && frame.end < end && frame.end !== frames[index - 1]?.end);
}

// Replay screenshots here; the native cursor-context lane has its own tests.
async function render(file, { cols = 120, rows = 40 }, timing) {
  const capture = fs.readFileSync(file, 'utf8');
  // Plain transcript files use LF without carriage returns. Raw PTY recordings carry
  // their original CR/VT sequences and must not be converted before replay.
  const raw = /[\x1b\x08\x0e\x0f\x9b]|\r(?!\n)/u.test(capture);
  const terminal = new Terminal({ cols, rows, scrollback: 200, allowProposedApi: true,
    logLevel: 'off', convertEol: !raw, vtExtensions: { kittyKeyboard: true } });
  try {
    terminal.loadAddon(new Unicode11Addon());
    terminal.unicode.activeVersion = '11';
    let title = '';
    terminal.onTitleChange((value) => { title = value; });
    const frames = [];
    let start = 0;
    for (const { label, end } of [...timedCheckpoints(capture, timing), { label: 'final', end: capture.length }]) {
      await new Promise((resolve) => terminal.write(capture.slice(start, end), resolve));
      start = end;
      const buffer = terminal.buffer.active;
      const screen = Array.from({ length: rows }, (_, row) =>
        buffer.getLine(buffer.baseY + row)?.translateToString(true) ?? '');
      const lines = screen.map((line) => line.trimEnd()).filter((line) => line.trim().length);
      frames.push({ label, title, lines, alternateScreen: buffer.type === 'alternate' });
    }
    return frames;
  } finally {
    terminal.dispose();
  }
}

function fixtureFiles(dir) {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const file = path.join(dir, entry.name);
    return entry.isDirectory() ? fixtureFiles(file) : [file];
  });
}

// Prefer the most specific filename prefix: capture commands may instead be paths,
// shell harnesses, or aliases shared between OpenCode generations.
const agents = ['antigravity', 'claude', 'cline', 'codex', 'cursor-agent', 'dsh', 'freebuff',
  'hermes', 'muse', 'omp', 'opencode', 'pi', 'prime-agent', 'qoder-cn', 'qoder', 'zcode'];
function identify(stem) {
  const name = path.basename(stem);
  if (/^(pwsh|zsh)-/.test(name)) return { agent: '', shellForeground: true };
  if (name.startsWith('opencode-2-')) return { agent: 'opencode2', shellForeground: false };
  const prefix = agents.find((candidate) => name.startsWith(`${candidate}-`));
  if (!prefix) throw new Error(`Missing TUI agent mapping for ${stem}`);
  return { agent: prefix === 'cursor-agent' ? 'cursor' : prefix, shellForeground: false };
}

async function main() {
  const files = fixtureFiles(root).sort();
  const captures = new Map();
  const metadata = new Set();
  const timings = new Map();
  for (const file of files) {
    if (file.endsWith('.meta.json')) metadata.add(file.slice(0, -'.meta.json'.length));
    if (file.endsWith('.timing.json')) timings.set(file.slice(0, -'.timing.json'.length), file);
    if (file.endsWith('.ansi')) captures.set(file.slice(0, -4), file);
    if (file.endsWith('.txt') && !captures.has(file.slice(0, -4))) captures.set(file.slice(0, -4), file);
  }
  const cases = [];
  let ansi = 0;
  for (const [stem, file] of captures) {
    if (file.endsWith('.ansi')) ansi++;
    const meta = metadata.has(stem) ? JSON.parse(fs.readFileSync(`${stem}.meta.json`, 'utf8')) : {};
    const timing = timings.has(stem) ? JSON.parse(fs.readFileSync(timings.get(stem), 'utf8')) : null;
    const name = path.relative(root, file);
    for (const { label, ...screen } of await render(file, meta, timing)) {
      const base = { ...screen, ...identify(stem), painted: screen.lines.length !== 0 };
      for (const [variant, outputAgeMS, launchReadiness] of [
        ['no-output-clock', -1, false], ['fresh-output', 50, false],
        ['quiet-output', 5000, false], ['quiet-launch', 5000, true],
      ]) {
        const input = { ...base, outputAgeMS, titleAgeMS: screen.title ? outputAgeMS : -1, launchReadiness };
        const now = Date.now();
        const verdict = api.evaluate(input);
        cases.push({ name: `${name}/${label}/${variant}`, input, inspection: api.inspect(input), verdict, now });
      }
    }
  }
  process.stdout.write(JSON.stringify({ captures: captures.size, ansi,
    metadataWithoutCapture: [...metadata].filter((stem) => !captures.has(stem)).length, cases }));
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
