// Strict-enough YAML/TOML config parsing and validation for preview mode.
// Mirrors the Go bridge's user-visible contract: unknown fields are rejected,
// overrides cannot weaken risk tiers, and invalid values report the same
// error substrings.

import type { SafetyConfigDTO } from "./types";
import { encodeSafetyConfig } from "./format";

export const CONFIG_VERSION = 1;

export const DEFAULT_SAFETY: SafetyConfigDTO = {
  trashFirst: true,
  extraProtectedPaths: [],
  allowDestructive: false,
  maxConcurrency: 4,
};

export const DEFAULT_CONFIG_YAML = encodeSafetyConfig(DEFAULT_SAFETY, "yaml");

export type PreviewConfigFormat = "yaml" | "toml";

export interface PreviewOverride {
  enabled?: boolean;
  risk?: string;
  name?: string;
  description?: string;
  category?: string;
  tags?: string[];
  notes?: string;
}

export interface PreviewParsedConfig {
  version: number;
  safety: SafetyConfigDTO;
  overrides: Record<string, PreviewOverride>;
  customEntries: unknown[];
}

export interface PreviewConfigParseResult {
  config?: PreviewParsedConfig;
  errors: string[];
}

const TOP_LEVEL_KEYS = new Set(["version", "safety", "overrides", "entries"]);
const SAFETY_KEYS = new Set(["trash_first", "extra_protected_paths", "allow_destructive", "max_concurrency"]);
const OVERRIDE_KEYS = new Set(["enabled", "risk", "name", "description", "category", "tags", "notes"]);
const PRIMITIVE_TYPES = new Set(["fs", "git.worktree", "cmd", "app.bundle", "http.release"]);
const ID_RE = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;

export function isValidConfigID(value: string): boolean {
  return ID_RE.test(value);
}

export function riskSeverity(risk: string): number {
  switch (risk) {
    case "safe":
      return 0;
    case "caution":
      return 1;
    case "destructive":
      return 2;
    default:
      return -1;
  }
}

export function isValidRisk(risk: string): boolean {
  return risk === "safe" || risk === "caution" || risk === "destructive";
}

/** Validates a single extra protected path the way safety.NewPathGuard does. */
export function validateExtraProtectedPath(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return "safety: invalid extra protected path: empty entry";
  if (trimmed.includes("\u0000")) {
    return `safety: invalid extra protected path: ${JSON.stringify(raw)}: safety: path must be absolute or start with ~ or $HOME`;
  }
  const expanded =
    trimmed.startsWith("~") ||
    trimmed.startsWith("/") ||
    trimmed.startsWith("$HOME") ||
    trimmed.startsWith("${HOME}");
  if (!expanded) {
    return `safety: invalid extra protected path: ${JSON.stringify(raw)}: safety: path must be absolute or start with ~ or $HOME`;
  }
  return null;
}

/** Encodes a structured safety config plus overrides into one file format. */
export function encodePreviewConfig(
  safety: SafetyConfigDTO,
  overrides: Record<string, PreviewOverride>,
  format: PreviewConfigFormat,
): string {
  const ids = Object.keys(overrides).sort();
  if (ids.length === 0) return encodeSafetyConfig(safety, format);
  if (format === "toml") {
    const lines = [encodeSafetyConfig(safety, "toml").trimEnd(), ""];
    for (const id of ids) {
      const override = overrides[id];
      lines.push(`[overrides.${id}]`);
      if (override.enabled !== undefined) lines.push(`enabled = ${override.enabled}`);
      if (override.risk !== undefined) lines.push(`risk = ${JSON.stringify(override.risk)}`);
      if (override.name !== undefined) lines.push(`name = ${JSON.stringify(override.name)}`);
      if (override.description !== undefined) lines.push(`description = ${JSON.stringify(override.description)}`);
      if (override.category !== undefined) lines.push(`category = ${JSON.stringify(override.category)}`);
      if (override.tags !== undefined) lines.push(`tags = [${override.tags.map(tag => JSON.stringify(tag)).join(", ")}]`);
      if (override.notes !== undefined) lines.push(`notes = ${JSON.stringify(override.notes)}`);
      lines.push("");
    }
    return lines.join("\n");
  }
  const yamlLines = encodeSafetyConfig(safety, "yaml").trimEnd().split("\n");
  // Replace the trailing `overrides: {}` line with a populated mapping.
  const overridesIndex = yamlLines.findIndex(line => line.startsWith("overrides:"));
  if (overridesIndex >= 0) yamlLines.splice(overridesIndex, 1);
  yamlLines.push("overrides:");
  for (const id of ids) {
    const override = overrides[id];
    yamlLines.push(`  ${id}:`);
    if (override.enabled !== undefined) yamlLines.push(`    enabled: ${override.enabled}`);
    if (override.risk !== undefined) yamlLines.push(`    risk: ${JSON.stringify(override.risk)}`);
    if (override.name !== undefined) yamlLines.push(`    name: ${JSON.stringify(override.name)}`);
    if (override.description !== undefined) yamlLines.push(`    description: ${JSON.stringify(override.description)}`);
    if (override.category !== undefined) yamlLines.push(`    category: ${JSON.stringify(override.category)}`);
    if (override.tags !== undefined) {
      if (override.tags.length === 0) {
        yamlLines.push("    tags: []");
      } else {
        yamlLines.push("    tags:");
        for (const tag of override.tags) yamlLines.push(`      - ${JSON.stringify(tag)}`);
      }
    }
    if (override.notes !== undefined) yamlLines.push(`    notes: ${JSON.stringify(override.notes)}`);
  }
  yamlLines.push("entries: []");
  yamlLines.push("");
  return yamlLines.join("\n");
}

// ---- YAML subset parser ----------------------------------------------------

interface YamlLine {
  line: number;
  indent: number;
  content: string;
}

function stripComment(text: string): string {
  let quote: '"' | "'" | null = null;
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i];
    if (quote) {
      if (quote === '"' && ch === "\\") {
        i += 1;
      } else if (ch === quote) {
        if (quote === "'" && text[i + 1] === "'") i += 1;
        else quote = null;
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === "#" && (i === 0 || /\s/.test(text[i - 1]))) {
      return text.slice(0, i);
    }
  }
  return text;
}

function findUnquoted(text: string, target: string): number {
  let quote: '"' | "'" | null = null;
  let depth = 0;
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i];
    if (quote) {
      if (quote === '"' && ch === "\\") i += 1;
      else if (ch === quote) {
        if (quote === "'" && text[i + 1] === "'") i += 1;
        else quote = null;
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === "[" || ch === "{") {
      depth += 1;
    } else if (ch === "]" || ch === "}") {
      depth -= 1;
    } else if (ch === target && depth === 0) {
      return i;
    }
  }
  return -1;
}

function splitTopLevel(text: string, separator: string): string[] {
  const parts: string[] = [];
  let start = 0;
  let quote: '"' | "'" | null = null;
  let depth = 0;
  for (let i = 0; i < text.length; i += 1) {
    const ch = text[i];
    if (quote) {
      if (quote === '"' && ch === "\\") i += 1;
      else if (ch === quote) {
        if (quote === "'" && text[i + 1] === "'") i += 1;
        else quote = null;
      }
      continue;
    }
    if (ch === '"' || ch === "'") quote = ch;
    else if (ch === "[" || ch === "{") depth += 1;
    else if (ch === "]" || ch === "}") depth -= 1;
    else if (ch === separator && depth === 0) {
      parts.push(text.slice(start, i));
      start = i + 1;
    }
  }
  parts.push(text.slice(start));
  return parts;
}

function unquoteYamlScalar(raw: string): string | null {
  const text = raw.trim();
  if (text.length < 2) return null;
  const first = text[0];
  const last = text[text.length - 1];
  if (first !== last || (first !== '"' && first !== "'")) return null;
  const inner = text.slice(1, -1);
  if (first === "'") return inner.replace(/''/g, "'");
  let out = "";
  for (let i = 0; i < inner.length; i += 1) {
    const ch = inner[i];
    if (ch !== "\\") {
      out += ch;
      continue;
    }
    const next = inner[i + 1];
    i += 1;
    switch (next) {
      case "n":
        out += "\n";
        break;
      case "t":
        out += "\t";
        break;
      case "r":
        out += "\r";
        break;
      case '"':
        out += '"';
        break;
      case "\\":
        out += "\\";
        break;
      default:
        out += next ?? "";
    }
  }
  return out;
}

function parseYamlScalarOrInline(text: string, lineNumber: number, errors: string[]): unknown {
  const value = text.trim();
  if (value === "") return null;
  if (value.startsWith('"') || value.startsWith("'")) {
    const unquoted = unquoteYamlScalar(value);
    if (unquoted === null) {
      errors.push(`config: invalid config: yaml: line ${lineNumber}: found unexpected end of stream`);
      return value;
    }
    return unquoted;
  }
  if (value.startsWith("[")) {
    if (!value.endsWith("]")) {
      errors.push(`config: invalid config: yaml: line ${lineNumber}: did not find expected ',' or ']'`);
      return [];
    }
    const inner = value.slice(1, -1).trim();
    if (!inner) return [];
    return splitTopLevel(inner, ",")
      .map(part => part.trim())
      .filter(part => part !== "")
      .map(part => parseYamlScalarOrInline(part, lineNumber, errors));
  }
  if (value.startsWith("{")) {
    if (!value.endsWith("}")) {
      errors.push(`config: invalid config: yaml: line ${lineNumber}: did not find expected ',' or '}'`);
      return {};
    }
    const inner = value.slice(1, -1).trim();
    const object: Record<string, unknown> = {};
    if (!inner) return object;
    for (const part of splitTopLevel(inner, ",")) {
      const piece = part.trim();
      if (!piece) continue;
      const colon = findUnquoted(piece, ":");
      if (colon < 0) {
        errors.push(`config: invalid config: yaml: line ${lineNumber}: did not find expected ':'`);
        continue;
      }
      const key = unquoteYamlScalar(piece.slice(0, colon)) ?? piece.slice(0, colon).trim();
      object[key] = parseYamlScalarOrInline(piece.slice(colon + 1), lineNumber, errors);
    }
    return object;
  }
  const lowered = value.toLowerCase();
  if (lowered === "true") return true;
  if (lowered === "false") return false;
  if (lowered === "null" || value === "~") return null;
  if (/^[-+]?\d+$/.test(value)) return Number(value);
  if (/^[-+]?(?:\d+\.\d*|\.\d+)(?:[eE][-+]?\d+)?$/.test(value)) return Number(value);
  return value;
}

function tokenizeYaml(raw: string, errors: string[]): YamlLine[] {
  const lines: YamlLine[] = [];
  const rawLines = raw.replace(/\r\n/g, "\n").replace(/\r/g, "\n").split("\n");
  rawLines.forEach((rawLine, index) => {
    const lineNumber = index + 1;
    if (!rawLine.trim()) return;
    let indent = 0;
    while (indent < rawLine.length && (rawLine[indent] === " " || rawLine[indent] === "\t")) {
      if (rawLine[indent] === "\t") {
        errors.push(`config: invalid config: yaml: line ${lineNumber}: found character that cannot start any token`);
        return;
      }
      indent += 1;
    }
    if (indent > 64) {
      errors.push(`config: invalid config: yaml: line ${lineNumber}: excessive indentation`);
      return;
    }
    const content = stripComment(rawLine.slice(indent)).trimEnd();
    if (!content.trim()) return;
    if (indent === 0 && (content === "---" || content === "...")) return;
    lines.push({ line: lineNumber, indent, content });
  });
  return lines;
}

function isSequenceLine(content: string): boolean {
  return content === "-" || content.startsWith("- ");
}

function looksLikeKeyValue(text: string): boolean {
  return /^[A-Za-z0-9_.\-"']+\s*:/.test(text);
}

function parseYaml(raw: string): { root?: unknown; errors: string[] } {
  const errors: string[] = [];
  const lines = tokenizeYaml(raw, errors);
  if (errors.length > 0) return { errors };
  if (lines.length === 0) return { root: {}, errors };

  let index = 0;

  const parseInlineValue = (text: string, lineNumber: number): unknown =>
    parseYamlScalarOrInline(text, lineNumber, errors);

  const parseMapping = (indent: number): Record<string, unknown> => {
    const map: Record<string, unknown> = {};
    const seen = new Map<string, number>();
    while (index < lines.length) {
      const line = lines[index];
      if (line.indent < indent) break;
      if (line.indent > indent) {
        errors.push(`config: invalid config: yaml: line ${line.line}: did not find expected key`);
        index += 1;
        continue;
      }
      if (isSequenceLine(line.content)) break;
      const colon = findUnquoted(line.content, ":");
      if (colon < 0) {
        errors.push(`config: invalid config: yaml: line ${line.line}: could not find expected ':'`);
        index += 1;
        continue;
      }
      const rawKey = line.content.slice(0, colon).trim();
      const key = unquoteYamlScalar(rawKey) ?? rawKey;
      if (!key) {
        errors.push(`config: invalid config: yaml: line ${line.line}: found empty key`);
        index += 1;
        continue;
      }
      if (seen.has(key)) {
        errors.push(
          `config: invalid config: yaml: line ${line.line}: mapping key ${JSON.stringify(key)} already defined at line ${seen.get(key)}`,
        );
      }
      seen.set(key, line.line);
      const rest = line.content.slice(colon + 1).trim();
      index += 1;
      let value: unknown;
      if (rest === "") {
        if (index < lines.length && lines[index].indent > indent) {
          value = parseNode(lines[index].indent);
        } else if (index < lines.length && lines[index].indent === indent && isSequenceLine(lines[index].content)) {
          value = parseSequence(indent);
        } else {
          value = null;
        }
      } else {
        value = parseInlineValue(rest, line.line);
      }
      map[key] = value;
    }
    return map;
  };

  const parseSequence = (indent: number): unknown[] => {
    const arr: unknown[] = [];
    while (index < lines.length) {
      const line = lines[index];
      if (line.indent !== indent || !isSequenceLine(line.content)) break;
      const body = line.content === "-" ? "" : line.content.slice(2).trim();
      index += 1;
      if (body === "") {
        if (index < lines.length && lines[index].indent > indent) {
          arr.push(parseNode(lines[index].indent));
        } else {
          arr.push(null);
        }
        continue;
      }
      if (looksLikeKeyValue(body) && !body.startsWith("{") && !body.startsWith("[")) {
        const colon = findUnquoted(body, ":");
        if (colon >= 0) {
          const map: Record<string, unknown> = {};
          const rawKey = body.slice(0, colon).trim();
          const key = unquoteYamlScalar(rawKey) ?? rawKey;
          const rest = body.slice(colon + 1).trim();
          map[key] = rest === "" ? null : parseInlineValue(rest, line.line);
          if (index < lines.length && lines[index].indent > indent) {
            const childIndent = lines[index].indent;
            const nested = parseNode(childIndent);
            if (nested && typeof nested === "object" && !Array.isArray(nested)) {
              Object.assign(map, nested);
            } else if (Array.isArray(nested)) {
              errors.push(`config: invalid config: yaml: line ${line.line}: mapping values are not allowed in this context`);
            }
          }
          arr.push(map);
          continue;
        }
      }
      arr.push(parseInlineValue(body, line.line));
      if (index < lines.length && lines[index].indent > indent) {
        errors.push(`config: invalid config: yaml: line ${lines[index].line}: mapping values are not allowed in this context`);
        index += 1;
      }
    }
    return arr;
  };

  const parseNode = (indent: number): unknown => {
    if (index >= lines.length) return null;
    if (isSequenceLine(lines[index].content)) return parseSequence(indent);
    return parseMapping(indent);
  };

  const root = parseNode(lines[0].indent);
  if (index < lines.length) {
    errors.push(`config: invalid config: yaml: line ${lines[index].line}: did not find expected key`);
  }
  return { root, errors };
}

// ---- TOML subset parser ----------------------------------------------------

function parseTomlString(text: string, lineNumber: number, errors: string[]): string | null {
  const quote = text[0];
  if (text.length < 2 || text[text.length - 1] !== quote) {
    errors.push(`config: invalid config: toml: line ${lineNumber}: unterminated string`);
    return null;
  }
  const inner = text.slice(1, -1);
  if (quote === "'") return inner;
  let out = "";
  for (let i = 0; i < inner.length; i += 1) {
    const ch = inner[i];
    if (ch !== "\\") {
      out += ch;
      continue;
    }
    const next = inner[i + 1];
    i += 1;
    switch (next) {
      case "n":
        out += "\n";
        break;
      case "t":
        out += "\t";
        break;
      case "r":
        out += "\r";
        break;
      case '"':
        out += '"';
        break;
      case "\\":
        out += "\\";
        break;
      default:
        out += next ?? "";
    }
  }
  return out;
}

function parseTomlValue(text: string, lineNumber: number, errors: string[]): unknown {
  const value = text.trim();
  if (value === "") {
    errors.push(`config: invalid config: toml: line ${lineNumber}: expected value`);
    return null;
  }
  if (value.startsWith('"') || value.startsWith("'")) {
    return parseTomlString(value, lineNumber, errors);
  }
  if (value.startsWith("[")) {
    if (!value.endsWith("]")) {
      errors.push(`config: invalid config: toml: line ${lineNumber}: unterminated array`);
      return [];
    }
    const inner = value.slice(1, -1).trim();
    if (!inner) return [];
    return splitTopLevel(inner, ",")
      .map(part => part.trim())
      .filter(part => part !== "")
      .map(part => parseTomlValue(part, lineNumber, errors));
  }
  if (value.startsWith("{")) {
    if (!value.endsWith("}")) {
      errors.push(`config: invalid config: toml: line ${lineNumber}: unterminated inline table`);
      return {};
    }
    const inner = value.slice(1, -1).trim();
    const object: Record<string, unknown> = {};
    if (!inner) return object;
    for (const part of splitTopLevel(inner, ",")) {
      const piece = part.trim();
      if (!piece) continue;
      const equals = findUnquoted(piece, "=");
      if (equals < 0) {
        errors.push(`config: invalid config: toml: line ${lineNumber}: expected '=' after key`);
        continue;
      }
      const rawKey = piece.slice(0, equals).trim();
      const key = unquoteYamlScalar(rawKey) ?? rawKey;
      object[key] = parseTomlValue(piece.slice(equals + 1), lineNumber, errors);
    }
    return object;
  }
  if (value === "true") return true;
  if (value === "false") return false;
  if (/^[-+]?\d+$/.test(value)) return Number(value);
  if (/^[-+]?(?:\d+\.\d*|\.\d+)(?:[eE][-+]?\d+)?$/.test(value)) return Number(value);
  errors.push(`config: invalid config: toml: line ${lineNumber}: invalid value ${JSON.stringify(value)}`);
  return value;
}

function parseToml(raw: string): { root?: Record<string, unknown>; errors: string[] } {
  const errors: string[] = [];
  const root: Record<string, unknown> = {};
  let current: Record<string, unknown> = root;
  const declaredKeys = new Map<object, Set<string>>();
  const keySet = (obj: object): Set<string> => {
    let set = declaredKeys.get(obj);
    if (!set) {
      set = new Set();
      declaredKeys.set(obj, set);
    }
    return set;
  };
  const declaredTables = new Set<string>();

  const rawLines = raw.replace(/\r\n/g, "\n").replace(/\r/g, "\n").split("\n");
  for (let i = 0; i < rawLines.length; i += 1) {
    const lineNumber = i + 1;
    const content = stripComment(rawLines[i]).trim();
    if (!content) continue;
    if (content.startsWith("[")) {
      if (content.startsWith("[[")) {
        errors.push(`config: invalid config: toml: line ${lineNumber}: array of tables is not supported`);
        continue;
      }
      if (!content.endsWith("]")) {
        errors.push(`config: invalid config: toml: line ${lineNumber}: unterminated table header`);
        continue;
      }
      const name = content.slice(1, -1).trim();
      if (!name) {
        errors.push(`config: invalid config: toml: line ${lineNumber}: empty table name`);
        continue;
      }
      const segments = splitTopLevel(name, ".").map(segment => unquoteYamlScalar(segment.trim()) ?? segment.trim());
      if (segments.some(segment => !segment)) {
        errors.push(`config: invalid config: toml: line ${lineNumber}: invalid table name ${JSON.stringify(name)}`);
        continue;
      }
      let node = root;
      let valid = true;
      for (const segment of segments) {
        const existing = node[segment];
        if (existing === undefined) {
          const child: Record<string, unknown> = {};
          node[segment] = child;
          node = child;
        } else if (existing && typeof existing === "object" && !Array.isArray(existing)) {
          node = existing as Record<string, unknown>;
        } else {
          errors.push(`config: invalid config: toml: line ${lineNumber}: key ${JSON.stringify(segment)} is not a table`);
          valid = false;
          break;
        }
      }
      if (valid) {
        current = node;
        const tableName = segments.join(".");
        if (declaredTables.has(tableName)) {
          errors.push(`config: invalid config: toml: line ${lineNumber}: table ${JSON.stringify(tableName)} defined twice`);
        }
        declaredTables.add(tableName);
      }
      continue;
    }
    const equals = findUnquoted(content, "=");
    if (equals < 0) {
      errors.push(`config: invalid config: toml: line ${lineNumber}: expected '=' after key`);
      continue;
    }
    const rawKey = content.slice(0, equals).trim();
    if (!rawKey) {
      errors.push(`config: invalid config: toml: line ${lineNumber}: expected a key before '='`);
      continue;
    }
    const segments = splitTopLevel(rawKey, ".").map(segment => unquoteYamlScalar(segment.trim()) ?? segment.trim());
    if (segments.some(segment => !segment)) {
      errors.push(`config: invalid config: toml: line ${lineNumber}: invalid key ${JSON.stringify(rawKey)}`);
      continue;
    }
    const value = parseTomlValue(content.slice(equals + 1), lineNumber, errors);
    let node = current;
    for (let s = 0; s < segments.length - 1; s += 1) {
      const segment = segments[s];
      const existing = node[segment];
      if (existing === undefined) {
        const child: Record<string, unknown> = {};
        node[segment] = child;
        node = child;
      } else if (existing && typeof existing === "object" && !Array.isArray(existing)) {
        node = existing as Record<string, unknown>;
      } else {
        errors.push(`config: invalid config: toml: line ${lineNumber}: key ${JSON.stringify(segment)} is not a table`);
        node = {};
        break;
      }
    }
    const leaf = segments[segments.length - 1];
    if (keySet(node).has(leaf)) {
      errors.push(`config: invalid config: toml: line ${lineNumber}: key ${JSON.stringify(leaf)} was already set`);
      continue;
    }
    keySet(node).add(leaf);
    node[leaf] = value;
  }
  return { root, errors };
}

// ---- Shared validation -----------------------------------------------------

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function typeError(format: PreviewConfigFormat, message: string): string {
  return format === "toml"
    ? `config: invalid config: toml: strict mode: fields in the document are missing in the target struct: ${message}`
    : `config: invalid config: yaml: ${message}`;
}

function unknownFieldError(format: PreviewConfigFormat, field: string, owner: string): string {
  if (format === "toml") {
    return `config: invalid config: toml: strict mode: fields in the document are missing in the target struct: ${field} (in ${owner})`;
  }
  return `config: invalid config: yaml: field ${JSON.stringify(field)} not found in type ${owner}`;
}

function expectBoolean(value: unknown, format: PreviewConfigFormat, field: string, errors: string[]): boolean | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "boolean") {
    errors.push(`config: invalid config: ${format}: cannot unmarshal ${JSON.stringify(value)} into bool for ${field}`);
    return undefined;
  }
  return value;
}

function expectString(value: unknown, format: PreviewConfigFormat, field: string, errors: string[]): string | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "string") {
    errors.push(`config: invalid config: ${format}: cannot unmarshal ${JSON.stringify(value)} into string for ${field}`);
    return undefined;
  }
  return value;
}

function expectStringArray(value: unknown, format: PreviewConfigFormat, field: string, errors: string[]): string[] | undefined {
  if (value === undefined || value === null) return undefined;
  if (!Array.isArray(value)) {
    errors.push(`config: invalid config: ${format}: cannot unmarshal ${JSON.stringify(value)} into []string for ${field}`);
    return undefined;
  }
  const out: string[] = [];
  for (const item of value) {
    if (typeof item !== "string") {
      errors.push(`config: invalid config: ${format}: cannot unmarshal ${JSON.stringify(item)} into string for ${field}`);
      continue;
    }
    out.push(item);
  }
  return out;
}

function expectInt(value: unknown, format: PreviewConfigFormat, field: string, errors: string[]): number | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "number" || !Number.isInteger(value)) {
    errors.push(`config: invalid config: ${format}: cannot unmarshal ${JSON.stringify(value)} into int for ${field}`);
    return undefined;
  }
  return value;
}

/**
 * Parses and validates config text. builtinRisks maps built-in entry IDs to
 * their effective risk tier so overrides can be checked for downgrades and
 * unknown targets.
 */
export function parsePreviewConfig(
  raw: string,
  format: PreviewConfigFormat,
  builtinRisks: Record<string, string>,
): PreviewConfigParseResult {
  let parsedRoot: Record<string, unknown>;
  let errors: string[];
  if (format === "toml") {
    const parsed = parseToml(raw);
    if (parsed.errors.length > 0) return { errors: parsed.errors };
    parsedRoot = parsed.root ?? {};
    if (!isPlainObject(parsedRoot)) {
      return { errors: [`config: invalid config: toml: document root must be a table`] };
    }
    errors = [];
  } else {
    const parsed = parseYaml(raw);
    if (parsed.errors.length > 0) return { errors: parsed.errors };
    if (parsed.root === null || parsed.root === undefined) parsedRoot = {};
    else if (!isPlainObject(parsed.root)) {
      return { errors: [`config: invalid config: yaml: cannot unmarshal sequence into config.rawConfig`] };
    } else parsedRoot = parsed.root;
    errors = [];
  }

  for (const key of Object.keys(parsedRoot)) {
    if (!TOP_LEVEL_KEYS.has(key)) errors.push(unknownFieldError(format, key, "config.rawConfig"));
  }

  let version = CONFIG_VERSION;
  if (parsedRoot.version !== undefined && parsedRoot.version !== null) {
    const parsedVersion = expectInt(parsedRoot.version, format, "version", errors);
    if (parsedVersion !== undefined) version = parsedVersion;
  }

  const safety: SafetyConfigDTO = {
    trashFirst: true,
    extraProtectedPaths: [],
    allowDestructive: false,
    maxConcurrency: 4,
  };
  if (parsedRoot.safety !== undefined && parsedRoot.safety !== null) {
    if (!isPlainObject(parsedRoot.safety)) {
      errors.push(`config: invalid config: ${format}: cannot unmarshal into config.rawSafety`);
    } else {
      const rawSafety = parsedRoot.safety;
      for (const key of Object.keys(rawSafety)) {
        if (!SAFETY_KEYS.has(key)) errors.push(unknownFieldError(format, key, "config.rawSafety"));
      }
      const trashFirst = expectBoolean(rawSafety.trash_first, format, "safety.trash_first", errors);
      if (trashFirst !== undefined) safety.trashFirst = trashFirst;
      const allowDestructive = expectBoolean(rawSafety.allow_destructive, format, "safety.allow_destructive", errors);
      if (allowDestructive !== undefined) safety.allowDestructive = allowDestructive;
      const maxConcurrency = expectInt(rawSafety.max_concurrency, format, "safety.max_concurrency", errors);
      if (maxConcurrency !== undefined) safety.maxConcurrency = maxConcurrency;
      const paths = expectStringArray(rawSafety.extra_protected_paths, format, "safety.extra_protected_paths", errors);
      if (paths !== undefined) safety.extraProtectedPaths = paths;
    }
  }

  const overrides: Record<string, PreviewOverride> = {};
  if (parsedRoot.overrides !== undefined && parsedRoot.overrides !== null) {
    if (!isPlainObject(parsedRoot.overrides)) {
      errors.push(`config: invalid config: ${format}: cannot unmarshal into map[string]registry.Override`);
    } else {
      for (const [id, rawOverride] of Object.entries(parsedRoot.overrides)) {
        if (!isPlainObject(rawOverride)) {
          errors.push(`config: invalid config: ${format}: cannot unmarshal into registry.Override for overrides.${id}`);
          continue;
        }
        for (const key of Object.keys(rawOverride)) {
          if (!OVERRIDE_KEYS.has(key)) errors.push(unknownFieldError(format, key, "registry.Override"));
        }
        const override: PreviewOverride = {};
        const enabled = expectBoolean(rawOverride.enabled, format, `overrides.${id}.enabled`, errors);
        if (enabled !== undefined) override.enabled = enabled;
        const risk = expectString(rawOverride.risk, format, `overrides.${id}.risk`, errors);
        if (risk !== undefined) override.risk = risk;
        const name = expectString(rawOverride.name, format, `overrides.${id}.name`, errors);
        if (name !== undefined) override.name = name;
        const description = expectString(rawOverride.description, format, `overrides.${id}.description`, errors);
        if (description !== undefined) override.description = description;
        const category = expectString(rawOverride.category, format, `overrides.${id}.category`, errors);
        if (category !== undefined) override.category = category;
        const tags = expectStringArray(rawOverride.tags, format, `overrides.${id}.tags`, errors);
        if (tags !== undefined) override.tags = tags;
        const notes = expectString(rawOverride.notes, format, `overrides.${id}.notes`, errors);
        if (notes !== undefined) override.notes = notes;
        overrides[id] = override;
      }
    }
  }

  const customEntries: unknown[] = [];
  if (parsedRoot.entries !== undefined && parsedRoot.entries !== null) {
    if (!Array.isArray(parsedRoot.entries)) {
      errors.push(`config: invalid config: ${format}: cannot unmarshal into []registry.Entry`);
    } else {
      const seen = new Set<string>();
      parsedRoot.entries.forEach((rawEntry, index) => {
        if (!isPlainObject(rawEntry)) {
          errors.push(`config: invalid config: entries: entry ${index}: expected a mapping`);
          return;
        }
        const id = typeof rawEntry.id === "string" ? rawEntry.id : "";
        const label = id || `entry ${index}`;
        if (!isValidConfigID(id)) {
          errors.push(`config: invalid config: entries: entry ${index} (${JSON.stringify(id)}): registry: invalid entry id: ${JSON.stringify(id)} (must be kebab-case)`);
        }
        if (typeof rawEntry.name !== "string" || !rawEntry.name.trim()) {
          errors.push(`config: invalid config: entries: entry ${index} (${JSON.stringify(id)}): registry: invalid entry: entry ${JSON.stringify(id)}: name is required`);
        }
        if (typeof rawEntry.category !== "string" || !rawEntry.category.trim()) {
          errors.push(`config: invalid config: entries: entry ${index} (${JSON.stringify(id)}): registry: invalid entry: entry ${JSON.stringify(id)}: category is required`);
        }
        if (rawEntry.kind !== "cleanup" && rawEntry.kind !== "upgrade") {
          errors.push(`config: invalid config: entries: entry ${index} (${JSON.stringify(id)}): registry: invalid kind: entry ${JSON.stringify(id)}: ${JSON.stringify(rawEntry.kind)}`);
        }
        if (typeof rawEntry.risk !== "string" || !isValidRisk(rawEntry.risk)) {
          errors.push(`config: invalid config: entries: entry ${index} (${JSON.stringify(id)}): registry: invalid risk: entry ${JSON.stringify(id)}: ${JSON.stringify(rawEntry.risk)}`);
        }
        const primitive = rawEntry.primitive;
        if (!isPlainObject(primitive) || typeof primitive.type !== "string" || !PRIMITIVE_TYPES.has(primitive.type)) {
          errors.push(`config: invalid config: entries: entry ${index} (${JSON.stringify(id)}): registry: invalid primitive`);
        }
        if (id) {
          if (Object.prototype.hasOwnProperty.call(builtinRisks, id)) {
            errors.push(`config: invalid config: registry: duplicate entry id: custom entry ${JSON.stringify(id)} collides with a built-in entry; use an override`);
          } else if (seen.has(id)) {
            errors.push(`config: invalid config: registry: duplicate entry id: custom entry ${JSON.stringify(id)}`);
          }
          seen.add(id);
        }
        customEntries.push(rawEntry);
        void label;
      });
    }
  }

  if (errors.length > 0) return { errors };

  if (version !== CONFIG_VERSION) {
    return { errors: [`config: unsupported config version: ${version} (want ${CONFIG_VERSION})`] };
  }
  if (safety.maxConcurrency < 1) {
    return { errors: [`config: invalid config: safety.max_concurrency must be >= 1, got ${safety.maxConcurrency}`] };
  }
  for (const rawPath of safety.extraProtectedPaths) {
    const pathError = validateExtraProtectedPath(rawPath);
    if (pathError) {
      errors.push(`config: invalid config: safety.extra_protected_paths: ${pathError}`);
    }
  }

  const overrideIDs = Object.keys(overrides).sort((a, b) => a.localeCompare(b));
  for (const id of overrideIDs) {
    const override = overrides[id];
    if (!isValidConfigID(id)) {
      errors.push(`config: invalid config: registry: invalid override: ${JSON.stringify(id)} (must be kebab-case)`);
      continue;
    }
    if (override.risk !== undefined && !isValidRisk(override.risk)) {
      errors.push(`config: invalid config: registry: invalid override: entry ${JSON.stringify(id)}: invalid risk ${JSON.stringify(override.risk)}`);
    }
    if (override.name !== undefined && !override.name.trim()) {
      errors.push(`config: invalid config: registry: invalid override: entry ${JSON.stringify(id)}: name cannot be empty`);
    }
    if (override.category !== undefined && !override.category.trim()) {
      errors.push(`config: invalid config: registry: invalid override: entry ${JSON.stringify(id)}: category cannot be empty`);
    }
    for (const tag of override.tags ?? []) {
      if (!tag.trim()) {
        errors.push(`config: invalid config: registry: invalid override: entry ${JSON.stringify(id)}: tags contain an empty value`);
      }
    }
    const baseRisk = builtinRisks[id];
    if (baseRisk === undefined) {
      errors.push(`config: invalid config: registry: override references unknown entry: ${JSON.stringify(id)}`);
      continue;
    }
    if (override.risk !== undefined && isValidRisk(override.risk)) {
      if (riskSeverity(override.risk) < riskSeverity(baseRisk)) {
        errors.push(
          `config: invalid config: registry: override cannot weaken risk tier: entry ${JSON.stringify(id)}: cannot downgrade risk from ${baseRisk} to ${override.risk}`,
        );
      }
    }
  }

  if (errors.length > 0) return { errors };

  return {
    config: {
      version,
      safety,
      overrides,
      customEntries,
    },
    errors: [],
  };
}
