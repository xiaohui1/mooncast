// 本地/云端 SRT、ASS/SSA、VTT 字幕解码、转 WebVTT 与智能匹配引擎

/**
 * 自动检测字节流编码（UTF-16 LE/BE BOM、UTF-8 BOM、无 BOM UTF-16 启发式、UTF-8 严格校验、GB18030 回退）
 */
export function decodeSubtitleBytes(buf: ArrayBuffer): string {
  const bytes = new Uint8Array(buf);
  if (bytes.length === 0) return '';

  if (bytes.length >= 2 && bytes[0] === 0xff && bytes[1] === 0xfe) {
    return new TextDecoder('utf-16le').decode(bytes.subarray(2));
  }
  if (bytes.length >= 2 && bytes[0] === 0xfe && bytes[1] === 0xff) {
    return new TextDecoder('utf-16be').decode(bytes.subarray(2));
  }
  if (bytes.length >= 3 && bytes[0] === 0xef && bytes[1] === 0xbb && bytes[2] === 0xbf) {
    return new TextDecoder('utf-8').decode(bytes.subarray(3));
  }

  // 无 BOM 启发式检测 UTF-16 LE / BE（检查前 256 字节偶/奇位 0x00 比例 >= 30% 且另一位 < 5%）
  const sampleLen = Math.min(bytes.length, 256);
  let evenCount = 0;
  let oddCount = 0;
  let evenZeros = 0;
  let oddZeros = 0;
  for (let i = 0; i < sampleLen; i++) {
    if (i % 2 === 0) {
      evenCount++;
      if (bytes[i] === 0x00) evenZeros++;
    } else {
      oddCount++;
      if (bytes[i] === 0x00) oddZeros++;
    }
  }
  if (evenCount > 0 && oddCount > 0) {
    const evenRatio = evenZeros / evenCount;
    const oddRatio = oddZeros / oddCount;
    if (oddRatio >= 0.3 && evenRatio < 0.05) {
      return new TextDecoder('utf-16le').decode(bytes);
    }
    if (evenRatio >= 0.3 && oddRatio < 0.05) {
      return new TextDecoder('utf-16be').decode(bytes);
    }
  }

  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes);
  } catch {
    try {
      return new TextDecoder('gb18030').decode(bytes);
    } catch {
      return new TextDecoder('utf-8').decode(bytes);
    }
  }
}

export function isImageSubtitleFilename(name: string): boolean {
  return /\.(sup|sub|idx)$/i.test((name || '').trim());
}

export function srtToVtt(raw: string): string {
  const normalized = raw.replace(/\r\n?/g, '\n').replace(/^\uFEFF/, '').trim();
  if (!normalized) return '';
  const body = normalized.replace(
    /(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})/g,
    (_, h: string, mm: string, ss: string, frac: string) =>
      `${h.padStart(2, '0')}:${mm}:${ss}.${frac.padEnd(3, '0').slice(0, 3)}`
  );
  return 'WEBVTT\n\n' + body;
}

function assTimeToVtt(t: string): string {
  const m = t.trim().match(/^(\d{1,2}):(\d{2}):(\d{2})[.,](\d{1,3})$/);
  if (!m) return t.trim();
  const [, h, mm, ss, frac] = m;
  return `${h.padStart(2, '0')}:${mm}:${ss}.${frac.padEnd(3, '0').slice(0, 3)}`;
}

export function assToVtt(raw: string): string {
  const lines = raw.replace(/\r\n?/g, '\n').replace(/^\uFEFF/, '').split('\n');
  let currentSection = '';
  let formatFields: string[] = [];
  const cues: string[] = [];

  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed) continue;

    if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
      currentSection = trimmed.slice(1, -1).trim().toLowerCase();
      continue;
    }

    if (currentSection === 'events' && /^Format\s*:/i.test(trimmed)) {
      formatFields = trimmed
        .replace(/^Format\s*:/i, '')
        .split(',')
        .map((s) => s.trim().toLowerCase());
      continue;
    }

    if ((currentSection === 'events' || currentSection === '') && /^Dialogue\s*:/i.test(trimmed)) {
      const rest = trimmed.replace(/^Dialogue\s*:/i, '').trim();
      const parts = rest.split(',');
      const idxStart = formatFields.indexOf('start');
      const idxEnd = formatFields.indexOf('end');
      const idxText = formatFields.indexOf('text');
      const sIdx = idxStart >= 0 ? idxStart : 1;
      const eIdx = idxEnd >= 0 ? idxEnd : 2;
      const tIdx = idxText >= 0 ? idxText : 9;
      if (parts.length <= tIdx) continue;

      const rawText = parts.slice(tIdx).join(',');
      // 跳过包含 {\p1}~{\p9} 矢量绘图指令的行，防止特效 ASS 出现路径坐标乱码
      if (/\{[^}]*\\p[1-9](?![0-9])[^}]*\}/i.test(rawText)) continue;

      const start = assTimeToVtt(parts[sIdx]);
      const end = assTimeToVtt(parts[eIdx]);
      const text = rawText
        .replace(/\{[^}]*\}/g, '')
        .replace(/\\N/gi, '\n')
        .replace(/\\h/gi, ' ')
        .trim();
      if (text) {
        cues.push(`${start} --> ${end}\n${text}`);
      }
    }
  }
  if (!cues.length) return '';
  return 'WEBVTT\n\n' + cues.join('\n\n');
}

export function convertSubtitleToVttText(fileName: string, content: string): string | null {
  const low = (fileName || '').toLowerCase();
  const cleaned = (content || '').replace(/^\uFEFF/, '').trim();
  if (!cleaned) return null;

  let vtt = '';
  if (low.endsWith('.vtt')) {
    vtt = cleaned.startsWith('WEBVTT') ? cleaned : 'WEBVTT\n\n' + cleaned;
  } else if (low.endsWith('.srt')) {
    vtt = srtToVtt(cleaned);
  } else if (low.endsWith('.ass') || low.endsWith('.ssa')) {
    vtt = assToVtt(cleaned);
  } else {
    // 无扩展名时自动嗅探内容格式兜底转换
    if (/^WEBVTT(?:\s|$)/i.test(cleaned)) {
      vtt = cleaned;
    } else if (/\[Events\]/i.test(cleaned) || /^Dialogue\s*:/im.test(cleaned)) {
      vtt = assToVtt(cleaned);
    } else if (/-->/.test(cleaned)) {
      vtt = srtToVtt(cleaned);
    }
  }
  return vtt || null;
}

export function vttTextToBlobUrl(vttText: string): string {
  const blob = new Blob([vttText], { type: 'text/vtt;charset=utf-8' });
  return URL.createObjectURL(blob);
}

export function convertSubtitleToVttUrl(fileName: string, content: string): string | null {
  const vtt = convertSubtitleToVttText(fileName, content);
  if (!vtt) return null;
  return vttTextToBlobUrl(vtt);
}

function parseVttTimestampMs(ts: string): number | null {
  const parts = ts.trim().replace(',', '.').split(':');
  if (parts.length === 2) {
    const [mStr, sStr] = parts;
    const [secStr, msStr = '0'] = sStr.split('.');
    const m = Number(mStr);
    const s = Number(secStr);
    const ms = Number(msStr.padEnd(3, '0').slice(0, 3));
    if (!Number.isFinite(m) || !Number.isFinite(s) || !Number.isFinite(ms)) return null;
    return (m * 60 + s) * 1000 + ms;
  }
  if (parts.length === 3) {
    const [hStr, mStr, sStr] = parts;
    const [secStr, msStr = '0'] = sStr.split('.');
    const h = Number(hStr);
    const m = Number(mStr);
    const s = Number(secStr);
    const ms = Number(msStr.padEnd(3, '0').slice(0, 3));
    if (!Number.isFinite(h) || !Number.isFinite(m) || !Number.isFinite(s) || !Number.isFinite(ms)) return null;
    return ((h * 60 + m) * 60 + s) * 1000 + ms;
  }
  return null;
}

function formatVttTimestampMs(totalMs: number): string {
  const clamped = Math.max(0, Math.round(totalMs));
  const ms = clamped % 1000;
  const totalSec = Math.floor(clamped / 1000);
  const s = totalSec % 60;
  const totalMin = Math.floor(totalSec / 60);
  const m = totalMin % 60;
  const h = Math.floor(totalMin / 60);
  return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}.${String(ms).padStart(3, '0')}`;
}

export interface ParsedVttCue {
  start: number; // 秒
  end: number;   // 秒
  lines: string[];
}

const VTT_CUE_TIME_RE =
  /^(\d{1,2}:)?(\d{2}):(\d{2})\.(\d{1,3})\s*-->\s*(\d{1,2}:)?(\d{2}):(\d{2})\.(\d{1,3})/;

function vttMatchToSeconds(
  hPart: string | undefined,
  mStr: string,
  sStr: string,
  msStr: string
): number {
  const h = hPart ? Number(hPart.slice(0, -1)) : 0;
  const m = Number(mStr);
  const s = Number(sStr);
  const ms = Number(msStr.padEnd(3, '0').slice(0, 3));
  return h * 3600 + m * 60 + s + ms / 1000;
}

const HTML_ENTITY_MAP: Record<string, string> = {
  nbsp: ' ',
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
};

function cleanVttCueLine(rawLine: string): string[] {
  const withNewlines = rawLine.replace(/<br\s*\/?>/gi, '\n');
  const strippedTags = withNewlines.replace(
    /<\/?(?:i|b|u|c|v|lang|ruby|rt)[^>]*>/gi,
    ''
  );
  const decoded = strippedTags.replace(
    /&(nbsp|amp|lt|gt|quot);/gi,
    (full, name: string) => HTML_ENTITY_MAP[name.toLowerCase()] ?? full
  );
  return decoded
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean);
}

export function parseVttCues(rawVtt: string): ParsedVttCue[] {
  if (!rawVtt) return [];
  const rawLines = rawVtt.replace(/\r\n?/g, '\n').replace(/^\uFEFF/, '').split('\n');
  const cues: ParsedVttCue[] = [];

  let i = 0;
  while (i < rawLines.length) {
    const trimmed = rawLines[i].trim();
    const m = trimmed.match(VTT_CUE_TIME_RE);
    if (!m) {
      i++;
      continue;
    }

    const start = vttMatchToSeconds(m[1], m[2], m[3], m[4]);
    const end = vttMatchToSeconds(m[5], m[6], m[7], m[8]);
    const lines: string[] = [];

    i++;
    while (i < rawLines.length) {
      const nextTrimmed = rawLines[i].trim();
      if (!nextTrimmed || VTT_CUE_TIME_RE.test(nextTrimmed)) break;
      lines.push(...cleanVttCueLine(rawLines[i]));
      i++;
    }

    if (Number.isFinite(start) && Number.isFinite(end) && end > start && lines.length > 0) {
      cues.push({ start, end, lines });
    }
  }

  cues.sort((a, b) => a.start - b.start);
  return cues;
}

export function shiftVttTimestamps(rawVtt: string, offsetSec: number): string {
  if (!rawVtt || Math.abs(offsetSec) < 0.001) return rawVtt;
  const deltaMs = Math.round(offsetSec * 1000);
  return rawVtt.replace(
    /((?:\d{1,2}:)?\d{2}:\d{2}[.,]\d{1,3})\s*-->\s*((?:\d{1,2}:)?\d{2}:\d{2}[.,]\d{1,3})([^\r\n]*)/g,
    (full, startRaw: string, endRaw: string, tail: string) => {
      const sMs = parseVttTimestampMs(startRaw);
      const eMs = parseVttTimestampMs(endRaw);
      if (sMs === null || eMs === null) return full;
      const nextStart = Math.max(0, sMs + deltaMs);
      const nextEnd = Math.max(nextStart + 100, eMs + deltaMs);
      return `${formatVttTimestampMs(nextStart)} --> ${formatVttTimestampMs(nextEnd)}${tail}`;
    }
  );
}

const RELEASE_NOISE_RE =
  /^(?:4k|2160p|1080p|720p|480p|uhd|hdr\d*|dv|dovi|dolby|vision|remux|bluray|blu-ray|bdrip|webrip|web-dl|webdl|web|hdtv|x265|x264|h265|h264|hevc|avc|av1|aac|ac3|eac3|ddp\d*(?:\.\d)?|dts(?:-?hd)?|truehd|atmos|flac|10bit|8bit|proper|repack|complete|mkv|mp4|ts|m2ts|chs|cht|eng|sub|hq|60fps|120fps)$/i;

export function cleanSubtitleSearchTerm(raw: string): string {
  const noExt = (raw || '').replace(/\.(mkv|mp4|avi|mov|ts|m2ts|flv|wmv|rmvb|webm)$/i, '');
  const spaced = noExt
    .replace(/[【】[\]()（）{}]+/g, ' ')
    .replace(/[._]+/g, ' ')
    .trim();
  if (!spaced) return '';
  const tokens = spaced.split(/\s+/).filter(Boolean);
  const kept: string[] = [];
  for (const tk of tokens) {
    if (RELEASE_NOISE_RE.test(tk)) break;
    kept.push(tk);
  }
  const result = (kept.length > 0 ? kept : tokens).join(' ').trim();
  return result;
}

export function buildDefaultSubtitleSearchQuery(title: string, fileName: string): string {
  const fn = (fileName || '').trim();
  const hasReleasePattern =
    /s\d{1,2}[\s._-]*e\d{1,4}/i.test(fn) ||
    /[a-zA-Z]{2,}[.\s_-]+(?:\d{4}|2160p|1080p|720p|4k|bluray|web-?dl|webrip|x26[45]|hevc)/i.test(fn);
  if (fn && hasReleasePattern) {
    const cleanedFn = cleanSubtitleSearchTerm(fn);
    if (cleanedFn) return cleanedFn;
  }
  const cleanedTitle = cleanSubtitleSearchTerm(title);
  if (cleanedTitle) return cleanedTitle;
  return cleanSubtitleSearchTerm(fn) || (title || fn).trim();
}

export function extractSubtitleSearchHints(
  title: string,
  fileName: string
): { year?: string; season_ep?: string } {
  const combined = `${fileName || ''} ${title || ''}`;
  const sxe = combined.match(/\b(S\d{1,2}[\s._-]*E\d{1,4})\b/i);
  const year = combined.match(/\b(19\d{2}|20\d{2})\b/);
  return {
    year: year ? year[1] : undefined,
    season_ep: sxe ? sxe[1].replace(/[\s._-]+/g, '').toUpperCase() : undefined,
  };
}

function fileStem(name: string): string {
  return (name || '').replace(/\.[^.]+$/, '').trim().toLowerCase();
}

function extractEpisodeTag(name: string): { season?: number; ep: number } | null {
  const sxe = name.match(/s(\d{1,2})[\s._-]*e(\d{1,4})/i);
  if (sxe) {
    return { season: Number(sxe[1]), ep: Number(sxe[2]) };
  }
  const epMatch = name.match(/(?:^|[\s._\-\[\](【])(?:ep?|第)\s*0*(\d{1,4})\s*(?:集|话|回)?(?:$|[\s._\-\[\])】])/i);
  if (epMatch) {
    return { ep: Number(epMatch[1]) };
  }
  return null;
}

const STOP_WORDS = new Set([
  '4k', '2160p', '1080p', '720p', 'uhd', 'hdr', 'hdr10', 'dv', 'remux',
  'bluray', 'blu', 'ray', 'bdrip', 'webrip', 'web', 'dl', 'proper', 'repack',
  'x265', 'x264', 'h265', 'h264', 'hevc', 'avc', 'aac', 'ac3', 'dts', 'truehd',
  'atmos', '10bit', '8bit', 'mkv', 'mp4', 'ts', 'm2ts',
]);

function coreTokens(name: string): string[] {
  const rawTokens = fileStem(name)
    .split(/[._\s\-【】[\]()&+]+/)
    .map((t) => t.trim())
    .filter(Boolean);
  const out: string[] = [];
  for (const t of rawTokens) {
    if (STOP_WORDS.has(t)) break;
    out.push(t);
  }
  return out.length > 0 ? out : rawTokens;
}

function prefixSimilarity(videoName: string, subName: string): number {
  const vt = coreTokens(videoName);
  const st = coreTokens(subName);
  if (vt.length === 0 || st.length === 0) return 0;

  let commonPrefix = 0;
  const maxPrefix = Math.min(vt.length, st.length);
  while (commonPrefix < maxPrefix && vt[commonPrefix] === st[commonPrefix]) {
    commonPrefix++;
  }
  if (commonPrefix >= 2) return commonPrefix * 10;
  if (commonPrefix === 1 && vt.length === 1) return 10;

  // 若前几个有效片名/年份词有高重叠（允许中间夹杂个别差异词）
  const vHead = vt.slice(0, 6);
  const sHead = new Set(st.slice(0, 6));
  const overlap = vHead.filter((t) => sHead.has(t)).length;
  if (overlap >= 2 && overlap / Math.min(vHead.length, 6) >= 0.5) {
    return overlap * 6;
  }
  return 0;
}

export function subtitleQualityScore(label: string): number {
  const name = label || '';
  const low = name.toLowerCase();
  let score = 0;

  const isBilingual =
    /简英|中英|双语|特效/.test(name) ||
    /(?:^|[^a-z])(?:chs|sc|zh)[&._\-\s]*(?:eng|en)(?:[^a-z]|$)/i.test(low) ||
    /(?:^|[^a-z])(?:eng|en)[&._\-\s]*(?:chs|sc|zh)(?:[^a-z]|$)/i.test(low);
  const isSimplified =
    /简|中字|国语/.test(name) ||
    /(?:^|[^a-z])(?:chs|sc|zh(?:-?(?:cn|hans))?)(?:[^a-z]|$)/i.test(low);
  const isTraditional =
    /繁/.test(name) ||
    /(?:^|[^a-z])(?:cht|tc|zh(?:-?(?:tw|hk|hant))?)(?:[^a-z]|$)/i.test(low);

  if (isBilingual) score += 40;
  else if (isSimplified) score += 30;
  else if (isTraditional) score += 20;

  if (/\.(ass|ssa)$/i.test(low)) score += 8;
  else if (/\.srt$/i.test(low)) score += 5;
  else if (/\.vtt$/i.test(low)) score += 2;

  return score;
}

export function pickBestSubtitle<
  T extends { id: string; label: string; fid?: string; shareFid?: string }
>(
  subs: T[],
  videoFileName: string,
  opts?: { preferredFid?: string; preferredName?: string; isSingleMovie?: boolean }
): T | null {
  if (!subs || subs.length === 0) return null;

  // 1. 优先命中 preferredFid 或 preferredName
  if (opts?.preferredFid) {
    const pf = opts.preferredFid;
    const hitByFid = subs.find(
      (s) =>
        s.id === pf ||
        s.fid === pf ||
        s.shareFid === pf ||
        s.id === `cloud:${pf}` ||
        s.id === `share-sub:${pf}`
    );
    if (hitByFid) return hitByFid;
  }
  if (opts?.preferredName) {
    const pn = opts.preferredName;
    const hitByName = subs.find((s) => s.label === pn);
    if (hitByName) return hitByName;
  }

  const pickHighestQuality = (candidates: T[]): T =>
    [...candidates].sort((a, b) => subtitleQualityScore(b.label) - subtitleQualityScore(a.label))[0];

  // 2. 精确文件名 stem 包含匹配
  const vStem = fileStem(videoFileName || '');
  if (vStem) {
    const stemMatches = subs.filter((s) => {
      const sStem = fileStem(s.label);
      return Boolean(sStem) && (sStem.includes(vStem) || vStem.includes(sStem));
    });
    if (stemMatches.length > 0) return pickHighestQuality(stemMatches);
  }

  // 3. 剧集集号匹配（S01E01 / EP01 / 第1集）
  const vEp = extractEpisodeTag(videoFileName || '');
  if (vEp) {
    const epMatches = subs.filter((s) => {
      const sEp = extractEpisodeTag(s.label);
      if (!sEp || sEp.ep !== vEp.ep) return false;
      if (vEp.season !== undefined && sEp.season !== undefined) {
        return vEp.season === sEp.season;
      }
      return true;
    });
    if (epMatches.length > 0) return pickHighestQuality(epMatches);
  }

  // 4. 电影/视频核心词前缀相似度匹配
  if (videoFileName) {
    let bestSim = 0;
    let simMatches: T[] = [];
    for (const s of subs) {
      const sim = prefixSimilarity(videoFileName, s.label);
      if (sim > bestSim) {
        bestSim = sim;
        simMatches = [s];
      } else if (sim > 0 && sim === bestSim) {
        simMatches.push(s);
      }
    }
    if (simMatches.length > 0) return pickHighestQuality(simMatches);
  }

  // 5. 单部电影或单字幕或同目录兜底按质量评分择优
  if (opts?.isSingleMovie || subs.length === 1 || (opts?.isSingleMovie !== false && !vEp)) {
    return pickHighestQuality(subs);
  }

  return null;
}
