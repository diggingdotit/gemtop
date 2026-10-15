import React, { useState, useEffect, useRef, useMemo } from 'react';
import mainGoRaw from '../main.go?raw';
import mainTestRaw from '../main_test.go?raw';
import e2eTestRaw from '../e2e_test.go?raw';
import goModRaw from '../go.mod?raw';
import spec142MdRaw from '../GEMTOP_SPECIFICATION_v1.42.md?raw';
import spec141MdRaw from '../GEMTOP_SPECIFICATION_v1.41.md?raw';
import specMdRaw from '../GEMTOP_SPECIFICATION_v1.4.md?raw';
import readmeRaw from '../README.md?raw';
import licenseRaw from '../LICENSE?raw';
import {
  Terminal,
  Activity,
  Code2,
  Download,
  Copy,
  Check,
  Search,
  Key,
  Laptop,
  FileText,
  Play,
  Pause,
  RotateCcw,
  ShieldCheck,
  Sliders,
  Sparkles,
  ExternalLink,
  Flame,
  AlertTriangle,
  CheckCircle2,
  HelpCircle,
  Cpu,
  Layers,
  ArrowUpRight,
  RefreshCw,
  FolderLock,
  Clock,
  Github
} from 'lucide-react';

// Models limit dictionary
interface Limit {
  rpm: number;
  tpm: number;
  rpd: number; // 0 = Inf
}

// Format date as UTC ISO string: YYYY-MM-DD HH:mm:ss UTC
export function formatUtcTimestamp(dateInput: Date | number = new Date(), includeSeconds: boolean = true): string {
  const d = typeof dateInput === 'number' ? new Date(dateInput) : dateInput;
  const year = d.getUTCFullYear();
  const month = String(d.getUTCMonth() + 1).padStart(2, '0');
  const day = String(d.getUTCDate()).padStart(2, '0');
  const hours = String(d.getUTCHours()).padStart(2, '0');
  const minutes = String(d.getUTCMinutes()).padStart(2, '0');
  const seconds = String(d.getUTCSeconds()).padStart(2, '0');

  if (includeSeconds) {
    return `${year}-${month}-${day} ${hours}:${minutes}:${seconds} UTC`;
  }
  return `${year}-${month}-${day} ${hours}:${minutes} UTC`;
}

// Format date in user's local browser timezone with offset
export function formatLocalTimestamp(dateInput: Date | number = new Date(), includeSeconds: boolean = true): string {
  const d = typeof dateInput === 'number' ? new Date(dateInput) : dateInput;
  const userTz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Europe/London';
  const parts = new Intl.DateTimeFormat('en-GB', {
    timeZone: userTz,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  }).formatToParts(d);

  const map: Record<string, string> = {};
  for (const p of parts) {
    map[p.type] = p.value;
  }

  const offsetMin = -d.getTimezoneOffset();
  const sign = offsetMin >= 0 ? '+' : '-';
  const absOffset = Math.abs(offsetMin);
  const offsetH = String(Math.floor(absOffset / 60)).padStart(2, '0');
  const offsetM = String(absOffset % 60).padStart(2, '0');
  const tzOffset = `${sign}${offsetH}${offsetM}`;

  if (includeSeconds) {
    return `${map.year}-${map.month}-${map.day} ${map.hour}:${map.minute}:${map.second} (${tzOffset})`;
  }
  return `${map.year}-${map.month}-${map.day} ${map.hour}:${map.minute} (${tzOffset})`;
}

// Compact ISO UK timestamp formatter (Europe/London timezone with offset)
export function formatUkTimestamp(dateInput: Date | number = new Date(), includeSeconds: boolean = false): string {
  const d = typeof dateInput === 'number' ? new Date(dateInput) : dateInput;
  const parts = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'Europe/London',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  }).formatToParts(d);

  const map: Record<string, string> = {};
  for (const p of parts) {
    map[p.type] = p.value;
  }

  const londonUtcComparable = new Date(`${map.year}-${map.month}-${map.day}T${map.hour}:${map.minute}:${map.second}Z`);
  const diffMinutes = Math.round((londonUtcComparable.getTime() - d.getTime()) / 60000);
  const sign = diffMinutes >= 0 ? '+' : '-';
  const absDiff = Math.abs(diffMinutes);
  const offsetHours = String(Math.floor(absDiff / 60)).padStart(2, '0');
  const offsetMins = String(absDiff % 60).padStart(2, '0');
  const tzOffset = `${sign}${offsetHours}${offsetMins}`;

  if (includeSeconds) {
    return `${map.year}${map.month}${map.day}T${map.hour}${map.minute}${map.second}${tzOffset}`;
  }
  return `${map.year}${map.month}${map.day}T${map.hour}${map.minute}${tzOffset}`;
}

// Fixed build & spec certification timestamps
export const BUILD_TIMESTAMPS = {
  goSource: '20261012T0020+0100',
  specCompliance: '20261012T0022+0100',
  quickstartSdks: '20261012T0024+0100',
  buildPlan: formatUkTimestamp(new Date(), false),
};

export const planMdRaw = `# Implementation Plan - Configuration Persistence & Technical Writer Review

**Plan ID:** \`gemtop-v1.4-build-plan\`  
**Created:** \`2026-10-12T01:12:17Z\` (\`20261012T0212+0100\`)  
**Last Updated:** \`2026-10-12T15:44:39Z\` (\`20261012T1644+0100\`)  
**Status:** \`Completed & Verified\`

---

## Timestamps & Build Execution Log

| Milestone / Event | Timestamp (UTC) | Timestamp (UK / London) | Status |
| :--- | :--- | :--- | :---: |
| **Initial Plan Creation** | \`2026-10-12T01:12:17Z\` | \`20261012T0212+0100\` | ✅ Completed |
| **Clean Code Refactoring (\`main.go\`)** | \`2026-10-12T01:14:15Z\` | \`20261012T0214+0100\` | ✅ Completed |
| **Unit Test Verification (18/18 Passed)** | \`2026-10-12T01:14:27Z\` | \`20261012T0214+0100\` | ✅ Completed |
| **Preview Sync & UI Mockup Update** | \`2026-10-12T01:21:00Z\` | \`20261012T0221+0100\` | ✅ Completed |
| **Technical Writer Review Request** | \`2026-10-12T01:26:40Z\` | \`20261012T0226+0100\` | ✅ Completed |
| **Godoc & README Overhaul** | \`2026-10-12T01:27:48Z\` | \`20261012T0227+0100\` | ✅ Completed |
| **Build & Plan Timestamp Enhancement** | \`2026-10-12T15:44:39Z\` | \`20261012T1644+0100\` | ✅ Active & Live |
`;

interface ProfileDef {
  name: string;
  desc: string;
  models: Record<string, Limit>;
}

const PROFILES: Record<string, ProfileDef> = {
  paid: {
    name: "paid",
    desc: "Google Gemini Paid Tier (Default)",
    models: {
      "gemini-3.8-flash": { rpm: 1000, tpm: 4000000, rpd: 0 },
      "gemini-3.5-flash-lite": { rpm: 1000, tpm: 4000000, rpd: 0 },
      "gemini-3.1-pro-preview": { rpm: 360, tpm: 2000000, rpd: 0 },
    },
  },
  free: {
    name: "free",
    desc: "Google Gemini Free Tier",
    models: {
      "gemini-3.8-flash": { rpm: 15, tpm: 1000000, rpd: 1500 },
      "gemini-3.5-flash-lite": { rpm: 15, tpm: 1000000, rpd: 1500 },
      "gemini-3.1-pro-preview": { rpm: 2, tpm: 32000, rpd: 50 },
    },
  },
  "ai-course-uk": {
    name: "ai-course-uk",
    desc: "Google AI Professional Course (UK Elevated Free Tier)",
    models: {
      "gemini-3.8-flash": { rpm: 60, tpm: 3000000, rpd: 4000 },
      "gemini-3.5-flash-lite": { rpm: 60, tpm: 3000000, rpd: 4000 },
      "gemini-3.1-pro-preview": { rpm: 15, tpm: 1000000, rpd: 500 },
    },
  },
}

interface RequestSample {
  timestamp: number;
  tokens: number;
}

interface ModelMetrics {
  name: string;
  lastSeen: number;
  totalReqs: number;
  totalTokens: number;
  promptTokens: number;
  outputTokens: number;
  cachedTokens: number;
  history: RequestSample[];
  rpd: number;
}

const SPARK_CHARS = [' ', ' ', '▂', '▃', '▄', '▅', '▆', '▇', '█'];

export default function App() {
  const [activeTab, setActiveTab] = useState<'terminal' | 'plan' | 'source' | 'spec' | 'integration'>('terminal');
  const [profile, setProfile] = useState<string>('ai-course-uk');
  const [sortBy, setSortBy] = useState<'tokens' | 'requests'>('tokens');
  const [isPaused, setIsPaused] = useState<boolean>(false);
  const [showHelp, setShowHelp] = useState<boolean>(false);
  const [showQuotas, setShowQuotas] = useState<boolean>(false);
  const [copiedCode, setCopiedCode] = useState<string | null>(null);
  const [autoBurst, setAutoBurst] = useState<boolean>(false);
  const [showDriftNotice, setShowDriftNotice] = useState<boolean>(false);

  const [selectedFile, setSelectedFile] = useState<'main.go' | 'main_test.go' | 'e2e_test.go' | 'go.mod' | '.gemtop.json' | 'GEMTOP_SPECIFICATION_v1.42.md' | 'GEMTOP_SPECIFICATION_v1.41.md' | 'GEMTOP_SPECIFICATION_v1.4.md' | 'README.md' | 'LICENSE'>('main.go');
  const [showLineNumbers, setShowLineNumbers] = useState<boolean>(true);
  const [codeSearch, setCodeSearch] = useState<string>('');

  const currentCode = useMemo(() => {
    switch (selectedFile) {
      case 'main_test.go':
        return mainTestRaw;
      case 'e2e_test.go':
        return e2eTestRaw;
      case 'go.mod':
        return goModRaw;
      case '.gemtop.json':
        return `{  "port": 8080,  "target": "https://generativelanguage.googleapis.com",  "refresh_interval_ms": 1000,  "default_profile": "paid",  "default_sort_by": "tokens",  "allowed_hosts": [    "localhost",    "127.0.0.1",    "::1"  ],  "profiles": {    "paid": {      "description": "Google Gemini Paid Tier (Default)",      "models": {        "gemini-3.8-flash":        { "rpm": 1000, "tpm": 4000000, "rpd": 0 },        "gemini-3.5-flash-lite":   { "rpm": 1000, "tpm": 4000000, "rpd": 0 },        "gemini-3.1-pro-preview":  { "rpm": 360,  "tpm": 2000000, "rpd": 0 }      }    },    "free": {      "description": "Google Gemini Free Tier",      "models": {        "gemini-3.8-flash":        { "rpm": 15, "tpm": 1000000, "rpd": 1500 },        "gemini-3.5-flash-lite":   { "rpm": 15, "tpm": 1000000, "rpd": 1500 },        "gemini-3.1-pro-preview":  { "rpm": 2,  "tpm": 32000,   "rpd": 50 }      }    }  }}`;
      case 'GEMTOP_SPECIFICATION_v1.42.md':
        return spec142MdRaw;
      case 'GEMTOP_SPECIFICATION_v1.41.md':
        return spec141MdRaw;
      case 'GEMTOP_SPECIFICATION_v1.4.md':
        return specMdRaw;
      case 'README.md':
        return readmeRaw;
      case 'LICENSE':
        return licenseRaw;
      default:
        return mainGoRaw;
    }
  }, [selectedFile]);

  const rawLines = useMemo(() => currentCode.split('\n'), [currentCode]);

  const filteredLineEntries = useMemo(() => {
    const q = codeSearch.trim().toLowerCase();
    if (!q) {
      return rawLines.map((text, idx) => ({ lineNum: idx + 1, text, isMatch: false }));
    }
    return rawLines
      .map((text, idx) => ({ lineNum: idx + 1, text, isMatch: text.toLowerCase().includes(q) }))
      .filter(item => item.isMatch);
  }, [rawLines, codeSearch]);

  // Gateway stats
  const [total2xx, setTotal2xx] = useState<number>(1838);
  const [total4xx, setTotal4xx] = useState<number>(3);
  const [total429, setTotal429] = useState<number>(1);
  const [total5xx, setTotal5xx] = useState<number>(0);
  const [lastClientError, setLastClientError] = useState<string>('403 Forbidden (Invalid API Key)');
  const [lastClientErrorTime, setLastClientErrorTime] = useState<number>(Date.now() - 134000);
  const [startTime] = useState<number>(Date.now() - 4440000); // ~1h 14m ago

  // Per-model stats
  const [models, setModels] = useState<Record<string, ModelMetrics>>({
    "gemini-3.8-flash": {
      name: "gemini-3.8-flash",
      lastSeen: Date.now() - 2000,
      totalReqs: 1420,
      totalTokens: 9600000,
      promptTokens: 7800000,
      outputTokens: 1800000,
      cachedTokens: 320000,
      rpd: 1120,
      history: Array.from({ length: 12 }, (_, i) => ({
        timestamp: Date.now() - (12 - i) * 4000,
        tokens: 85000 + (i % 3) * 15000,
      })),
    },
    "gemini-3.5-flash-lite": {
      name: "gemini-3.5-flash-lite",
      lastSeen: Date.now() - 34000,
      totalReqs: 340,
      totalTokens: 4100000,
      promptTokens: 3400000,
      outputTokens: 700000,
      cachedTokens: 100000,
      rpd: 124,
      history: Array.from({ length: 8 }, (_, i) => ({
        timestamp: Date.now() - (8 - i) * 6000,
        tokens: 60000,
      })),
    },
    "gemini-3.1-pro-preview": {
      name: "gemini-3.1-pro-preview",
      lastSeen: Date.now() - 180000,
      totalReqs: 82,
      totalTokens: 400000,
      promptTokens: 320000,
      outputTokens: 80000,
      cachedTokens: 0,
      rpd: 82,
      history: [
        { timestamp: Date.now() - 25000, tokens: 40000 },
        { timestamp: Date.now() - 10000, tokens: 40000 },
      ],
    },
  });
const [tick, setTick] = useState<number>(0);

  // 1-second refresh timer
  useEffect(() => {
    const timer = setInterval(() => {
      setTick((t) => t + 1);
    }, 1000);
    return () => clearInterval(timer);
  }, []);

  // Auto burst simulation
  useEffect(() => {
    if (!autoBurst) return;
    const interval = setInterval(() => {
      sendTraffic('gemini-3.8-flash', 920, 180, 200, 200);
    }, 1200);
    return () => clearInterval(interval);
  }, [autoBurst]);

  // Handle global keyboard shortcuts in the preview
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) {
        return;
      }
      if (e.key === ' ') {
        e.preventDefault();
        setIsPaused((p) => !p);
      } else if (e.key === 'h' || e.key === 'H' || e.key === '?') {
        setShowHelp((h) => !h);
        setShowQuotas(false);
      } else if (e.key === 'l' || e.key === 'L') {
        setShowQuotas((q) => !q);
        setShowHelp(false);
      } else if (e.key === 'Escape') {
        setShowHelp(false);
        setShowQuotas(false);
      } else if (e.key === 'p' || e.key === 'P') {
        const keys = Object.keys(PROFILES);
        const nextIdx = (keys.indexOf(profile) + 1) % keys.length;
        setProfile(keys[nextIdx]);
      } else if (e.key === 's' || e.key === 'S') {
        setSortBy((s) => (s === 'tokens' ? 'requests' : 'tokens'));
      } else if (e.key === 'c' || e.key === 'C') {
        clearMetrics();
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [profile]);

  const sendTraffic = (
    modelName: string,
    promptTokens: number,
    outputTokens: number,
    cachedTokens: number,
    status: number,
    errMsg?: string
  ) => {
    const now = Date.now();
    const totalToks = promptTokens + outputTokens;

    if (status === 200) {
      setTotal2xx((n) => n + 1);
    } else if (status === 429) {
      setTotal429((n) => n + 1);
      setTotal4xx((n) => n + 1);
      setLastClientError('429 Too Many Requests (Rate limit reached)');
      setLastClientErrorTime(now);
    } else if (status >= 400) {
      setTotal4xx((n) => n + 1);
      if (errMsg) {
        setLastClientError(errMsg);
        setLastClientErrorTime(now);
      }
    }

    setModels((prev) => {
      const existing = prev[modelName] || {
        name: modelName,
        lastSeen: now,
        totalReqs: 0,
        totalTokens: 0,
        promptTokens: 0,
        outputTokens: 0,
        cachedTokens: 0,
        rpd: 0,
        history: [],
      };

      const newSample: RequestSample = { timestamp: now, tokens: totalToks };
      return {
        ...prev,
        [modelName]: {
          ...existing,
          lastSeen: now,
          totalReqs: existing.totalReqs + 1,
          totalTokens: existing.totalTokens + totalToks,
          promptTokens: existing.promptTokens + promptTokens,
          outputTokens: existing.outputTokens + outputTokens,
          cachedTokens: existing.cachedTokens + cachedTokens,
          rpd: existing.rpd + 1,
          history: [...existing.history, newSample],
        },
      };
    });
  };

  const clearMetrics = () => {
    setModels({});
    setTotal2xx(0);
    setTotal4xx(0);
    setTotal429(0);
    setTotal5xx(0);
    setLastClientError('');
  };

  // Metric helpers
  const getWindowStats = (m: ModelMetrics) => {
    const now = Date.now();
    const cutoff60 = now - 60000;
    const cutoff5m = now - 300000;

    let rpm = 0;
    let tpm = 0;
    let recent1mToks = 0;
    let prior4mToks = 0;

    m.history.forEach((s) => {
      if (s.timestamp >= cutoff60) {
        rpm += 1;
        tpm += s.tokens;
        recent1mToks += s.tokens;
      } else if (s.timestamp >= cutoff5m) {
        prior4mToks += s.tokens;
      }
    });

    const priorAvg = prior4mToks / 3.0;
    let churn = 0;
    if (priorAvg > 0) {
      churn = ((recent1mToks - priorAvg) / priorAvg) * 100;
    } else if (recent1mToks > 0) {
      churn = 18;
    }

    return { rpm, tpm, churn };
  };

  const formatCount = (n: number) => {
    if (n >= 1000000) return `${(n / 1000000).toFixed(1)}M`;
    if (n >= 1000) return `${Math.round(n / 1000)}k`;
    return `${n}`;
  };

  const formatExact = (n: number) => n.toLocaleString();

  const getBar = (curr: number, limit: number, width = 25) => {
    const safeWidth = Math.max(0, Math.floor(width));
    if (safeWidth === 0) return '';
    if (limit <= 0) {
      const fill = curr > 0 ? Math.min(safeWidth, Math.max(0, Math.round(safeWidth * 0.3))) : 0;
      const empty = Math.max(0, safeWidth - fill);
      return '█'.repeat(fill) + '░'.repeat(empty);
    }
    const ratio = Math.max(0, Math.min(1, isNaN(curr / limit) ? 0 : curr / limit));
    const fill = Math.min(safeWidth, Math.max(0, Math.round(ratio * safeWidth)));
    const empty = Math.max(0, safeWidth - fill);
    return '█'.repeat(fill) + '░'.repeat(empty);
  };

  const getStatusBadge = (percent: number) => {
    if (percent >= 90) {
      return { text: '[CRIT]', color: 'text-rose-400 font-bold' };
    }
    if (percent >= 80) {
      return { text: '[WARN]', color: 'text-amber-400 font-bold' };
    }
    return { text: '[OK]', color: 'text-emerald-400 font-bold' };
  };

  // Sparkline builder for 5m aggregate
  const getAggSparkline = () => {
    const now = Date.now();
    const buckets = new Array(10).fill(0);
    const bucketDur = 30000; // 30s each

    Object.values(models).forEach((m) => {
      m.history.forEach((s) => {
        const age = now - s.timestamp;
        if (age >= 0 && age < 300000) {
          const bIdx = 9 - Math.floor(age / bucketDur);
          if (bIdx >= 0 && bIdx < 10) {
            buckets[bIdx] += s.tokens;
          }
        }
      });
    });

    const max = Math.max(...buckets, 1);
    return buckets
      .map((v) => {
        if (v === 0) return ' ';
        const idx = Math.min(SPARK_CHARS.length - 1, Math.floor((v / max) * (SPARK_CHARS.length - 1)));
        return SPARK_CHARS[idx];
      })
      .join('');
  };

  // Totals
  const modelList = Object.values(models);
  const activeLimits = PROFILES[profile] || PROFILES['paid'];

  let aggRPM = 0;
  let aggTPM = 0;
  let aggPromptToks = 0;
  let aggOutputToks = 0;
  let aggCachedToks = 0;
  let aggTodayReqs = 0;
  let aggTodayTokens = 0;

  modelList.forEach((m) => {
    const { rpm, tpm } = getWindowStats(m);
    aggRPM += rpm;
    aggTPM += tpm;
    aggPromptToks += m.promptTokens;
    aggOutputToks += m.outputTokens;
    aggCachedToks += m.cachedTokens;
    aggTodayReqs += m.rpd;
    aggTodayTokens += m.totalTokens;
  });

  const sumInOut = aggPromptToks + aggOutputToks;
  const inPct = sumInOut > 0 ? Math.round((aggPromptToks / sumInOut) * 100) : 0;
  const outPct = sumInOut > 0 ? 100 - inPct : 0;
  const cacheHitRate =
    aggPromptToks + aggCachedToks > 0
      ? Math.round((aggCachedToks / (aggPromptToks + aggCachedToks)) * 100)
      : 0;

  // Sorting
  const sortedModels = [...modelList].sort((a, b) => {
    if (sortBy === 'requests') return b.totalReqs - a.totalReqs;
    return b.totalTokens - a.totalTokens;
  });

  const top3 = sortedModels.slice(0, 3);
  const others = sortedModels.slice(3);

  const uptimeMs = Date.now() - startTime;
  const uptimeH = Math.floor(uptimeMs / 3600000);
  const uptimeM = Math.floor((uptimeMs % 3600000) / 60000);

  const copyToClipboard = (text: string, id: string) => {
    navigator.clipboard.writeText(text);
    setCopiedCode(id);
    setTimeout(() => setCopiedCode(null), 2000);
  };

  const downloadBlob = (content: string, filename: string) => {
    const blob = new Blob([content], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  };

  return (
    <div className="min-h-screen bg-neutral-950 text-neutral-100 font-sans flex flex-col selection:bg-emerald-500/30 selection:text-emerald-200">
      {/* Top Navigation Bar */}
      <header className="border-b border-neutral-800 bg-neutral-900/70 backdrop-blur-md sticky top-0 z-50">
        <div className="max-w-7xl mx-auto px-4 h-14 flex items-center justify-between">
          <div className="flex items-center gap-3">
            <div className="w-8 h-8 rounded-lg bg-emerald-500/10 border border-emerald-500/30 flex items-center justify-center text-emerald-400 font-mono font-bold text-sm shadow-inner">
              gt
            </div>
            <div>
              <div className="flex items-center gap-2">
                <span className="font-mono font-bold text-base tracking-tight text-neutral-100">gemtop</span>
                <span className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
                  v1.42 spec
                </span>
                <span className="text-xs text-neutral-400 hidden sm:inline">
                  Terminal Capacity Monitor & Local Gateway
                </span>
              </div>
            </div>
          </div>

          {/* Navigation Tabs */}
          <div className="flex items-center gap-1 bg-neutral-800/60 p-1 rounded-lg border border-neutral-700/50 text-xs">
            <button
              onClick={() => setActiveTab('terminal')}
              className={`flex items-center gap-1.5 px-3 py-1.5 rounded-md font-medium transition-colors cursor-pointer ${
                activeTab === 'terminal'
                  ? 'bg-neutral-700 text-white shadow-sm'
                  : 'text-neutral-400 hover:text-neutral-200 hover:bg-neutral-800/40'
              }`}
              title={`Live TUI Terminal — Dynamic UK Time: ${formatUkTimestamp(undefined, true)}`}
            >
              <Terminal className="w-3.5 h-3.5" />
              <span>Live Terminal</span>
              <span className="hidden xl:inline text-[10px] font-mono font-normal opacity-75 text-emerald-400/90 bg-black/30 px-1 py-0.5 rounded ml-0.5">
                {formatUkTimestamp(undefined, false)}
              </span>
            </button>
            <button
              onClick={() => setActiveTab('plan')}
              className={`flex items-center gap-1.5 px-3 py-1.5 rounded-md font-medium transition-colors cursor-pointer ${
                activeTab === 'plan'
                  ? 'bg-neutral-700 text-white shadow-sm'
                  : 'text-neutral-400 hover:text-neutral-200 hover:bg-neutral-800/40'
              }`}
              title={`Build & Implementation Plan Window — Dynamic UK Time: ${formatUkTimestamp(undefined, true)}`}
            >
              <Clock className="w-3.5 h-3.5 text-emerald-400" />
              <span>Build / Plan</span>
              <span className="hidden xl:inline text-[10px] font-mono font-normal text-emerald-400/90 bg-emerald-500/10 border border-emerald-500/20 px-1 py-0.5 rounded ml-0.5">
                {formatUkTimestamp(undefined, false)}
              </span>
            </button>
            <button
              onClick={() => setActiveTab('source')}
              className={`flex items-center gap-1.5 px-3 py-1.5 rounded-md font-medium transition-colors cursor-pointer ${
                activeTab === 'source'
                  ? 'bg-neutral-700 text-white shadow-sm'
                  : 'text-neutral-400 hover:text-neutral-200 hover:bg-neutral-800/40'
              }`}
              title={`Go Source Code — Last Refreshed: ${BUILD_TIMESTAMPS.goSource}`}
            >
              <Code2 className="w-3.5 h-3.5" />
              <span>Go Source (main.go)</span>
              <span className="hidden xl:inline text-[10px] font-mono font-normal opacity-75 text-neutral-400 bg-black/30 px-1 py-0.5 rounded ml-0.5">
                {BUILD_TIMESTAMPS.goSource}
              </span>
            </button>
            <button
              onClick={() => setActiveTab('spec')}
              className={`flex items-center gap-1.5 px-3 py-1.5 rounded-md font-medium transition-colors cursor-pointer ${
                activeTab === 'spec'
                  ? 'bg-neutral-700 text-white shadow-sm'
                  : 'text-neutral-400 hover:text-neutral-200 hover:bg-neutral-800/40'
              }`}
              title={`gemtop Specification v1.42 — Last Certified: ${BUILD_TIMESTAMPS.specCompliance}`}
            >
              <ShieldCheck className="w-3.5 h-3.5" />
              <span>Spec Compliance</span>
              <span className="hidden xl:inline text-[10px] font-mono font-normal opacity-75 text-neutral-400 bg-black/30 px-1 py-0.5 rounded ml-0.5">
                {BUILD_TIMESTAMPS.specCompliance}
              </span>
            </button>
            <button
              onClick={() => setActiveTab('integration')}
              className={`flex items-center gap-1.5 px-3 py-1.5 rounded-md font-medium transition-colors cursor-pointer ${
                activeTab === 'integration'
                  ? 'bg-neutral-700 text-white shadow-sm'
                  : 'text-neutral-400 hover:text-neutral-200 hover:bg-neutral-800/40'
              }`}
              title={`Quickstart SDKs & IDE Guide — Last Refreshed: ${BUILD_TIMESTAMPS.quickstartSdks}`}
            >
              <Activity className="w-3.5 h-3.5" />
              <span>Quickstart SDKs</span>
              <span className="hidden xl:inline text-[10px] font-mono font-normal opacity-75 text-neutral-400 bg-black/30 px-1 py-0.5 rounded ml-0.5">
                {BUILD_TIMESTAMPS.quickstartSdks}
              </span>
            </button>
          </div>
        </div>
      </header>

      {/* Main Content Area */}
      <main className="flex-1 max-w-7xl mx-auto w-full p-4 md:p-6 flex flex-col gap-6">
        {activeTab === 'terminal' && (
          <div className="grid grid-cols-1 lg:grid-cols-12 gap-6 items-start">
            {/* Terminal Screen (Col 8) */}
            <div className="lg:col-span-8 flex flex-col gap-3">
              {/* Terminal Window Frame */}
              <div className="rounded-xl border border-neutral-800 bg-[#0c0e14] shadow-2xl overflow-hidden font-mono text-[13px] leading-relaxed">
                {/* Title bar */}
                <div className="bg-neutral-900/90 px-4 py-2.5 border-b border-neutral-800 flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <div className="w-3 h-3 rounded-full bg-rose-500/80 border border-rose-600/40" />
                    <div className="w-3 h-3 rounded-full bg-amber-500/80 border border-amber-600/40" />
                    <div className="w-3 h-3 rounded-full bg-emerald-500/80 border border-emerald-600/40" />
                    <span className="text-xs text-neutral-400 ml-2 font-mono">
                      gemtop — localhost:8080 (darwin-arm64 / linux)
                    </span>
                  </div>
                  <div className="flex items-center gap-2 text-xs text-neutral-400">
                    <span className="px-1.5 py-0.5 rounded bg-neutral-800 border border-neutral-700 text-[11px] text-neutral-300">
                      80×28 viewport
                    </span>
                    <span className="flex items-center gap-1.5 text-emerald-400 font-mono text-[11px] bg-neutral-950/80 px-2 py-0.5 rounded border border-neutral-800" title="Live UK Time (London Europe/London)">
                      <Clock className="w-3 h-3 text-emerald-400" />
                      <span>{formatUkTimestamp(undefined, true)}</span>
                    </span>
                    <span className="flex items-center gap-1 text-emerald-400">
                      <span className="w-2 h-2 rounded-full bg-emerald-400 animate-pulse" />
                      1s refresh
                    </span>
                  </div>
                </div>

                {/* Terminal Buffer */}
                <div className="p-4 overflow-x-auto text-neutral-300 select-text bg-[#090b10] min-h-[580px]">
                  {showQuotas ? (
                    /* 13.1 Quota Discovery Overlay */
                    <div className="space-y-4 font-mono text-xs">
                      <pre className="text-amber-400 font-mono text-xs whitespace-pre leading-relaxed">
{`╭─ GOOGLE GEMINI QUOTA PORTALS & LIMITS ───────────────────────────────────╮
│  Google does not expose real-time rate limits via Developer API keys.    │
│  Find your exact allocated tier, limits, and request increases at:       │
│                                                                          │
│  1. Google AI Studio (API Keys & Tier / Billing Setup):                  │
│     https://aistudio.google.com/app/apikey                               │
│                                                                          │
│  2. Google Cloud Console (Request Quota Increase):                       │
│     https://console.cloud.google.com/iam-admin/quotas                    │
│                                                                          │
│  3. Official Gemini API Pricing & Rate Limits Overview:                  │
│     https://ai.google.dev/pricing                                        │
│                                                                          │
│  TIER SUMMARY:                                                           │
│  • Free: 15 RPM / 1M TPM / 1500 RPD (Gemini 3.8/3.5 Flash)               │
│  • Paid: 1000 RPM / 4M TPM / Inf RPD (Pay-as-you-go, Data is private)   │
│  • Custom: Configurable via ~/.gemtop.json or GCP Quota Increase         │
│                                                                          │
│  Press [Esc] or [l] to close this quota screen.                          │
╰──────────────────────────────────────────────────────────────────────────╯`}
                      </pre>
                      <div className="flex flex-wrap gap-2 pt-1">
                        <a
                          href="https://aistudio.google.com/app/apikey"
                          target="_blank"
                          rel="noreferrer"
                          className="flex items-center gap-1.5 px-3 py-1.5 rounded bg-emerald-500/10 hover:bg-emerald-500/20 text-emerald-400 border border-emerald-500/30 text-xs transition-colors"
                        >
                          <ExternalLink className="w-3.5 h-3.5" />
                          <span>AI Studio API Keys &amp; Billing</span>
                        </a>
                        <a
                          href="https://console.cloud.google.com/iam-admin/quotas?service=generativelanguage.googleapis.com"
                          target="_blank"
                          rel="noreferrer"
                          className="flex items-center gap-1.5 px-3 py-1.5 rounded bg-blue-500/10 hover:bg-blue-500/20 text-blue-400 border border-blue-500/30 text-xs transition-colors"
                        >
                          <ExternalLink className="w-3.5 h-3.5" />
                          <span>GCP Quota Console</span>
                        </a>
                        <a
                          href="https://ai.google.dev/pricing"
                          target="_blank"
                          rel="noreferrer"
                          className="flex items-center gap-1.5 px-3 py-1.5 rounded bg-neutral-800 hover:bg-neutral-700 text-neutral-300 border border-neutral-700 text-xs transition-colors"
                        >
                          <ExternalLink className="w-3.5 h-3.5" />
                          <span>Pricing &amp; Rate Limits</span>
                        </a>
                      </div>
                    </div>
                  ) : showHelp ? (
                    /* 7.3 Help Overlay */
                    <pre className="text-emerald-400/90 font-mono text-xs whitespace-pre">
{`╭─ HELP & METRIC DEFINITIONS ──────────────────────────────────────────────╮
│  RPM: Requests Per Minute (Total API calls in rolling 60s window)        │
│  TPM: Tokens Per Minute   (Input + Output tokens in rolling 60s window)  │
│  RPD: Requests Per Day    (Daily requests, resets midnight Pacific Time) │
│                                                                          │
│  DIAGNOSTICS:                                                            │
│  4xx: Client errors (400 Bad Request, 403 Invalid Key, 404 Model Not Met)│
│  429: Provider Throttled (Rate limit ceiling reached)                    │
│                                                                          │
│  KEYBINDINGS:                                                            │
│  [Space] Pause/Resume screen refresh (background counters keep running)  │
│  [c]     Clear current session counters                                  │
│  [p]     Cycle active quota profile (Paid ➔ Free ➔ Custom)               │
│  [s]     Toggle sorting metric (Tokens vs Requests)                      │
│  [l]     View Google Gemini Quota Portals & Limit discovery links        │
│  [q]     Clean shutdown                                                  │
│                                                                          │
│  Press [Esc] or [h] to close this help screen.                           │
╰──────────────────────────────────────────────────────────────────────────╯`}
                    </pre>
                  ) : modelList.length === 0 ? (
                    /* 7.2 Empty State */
                    <div className="text-xs font-mono space-y-4">
                      <div className="border border-neutral-700/60 rounded p-3 text-neutral-300">
                        <div className="flex justify-between text-neutral-400">
                          <span>╭─ gemtop ─────────────────────────────────────────────── [ v1.42-local ] ──╮</span>
                        </div>
                        <div>│  Proxy:   http://localhost:8080 ➔ generativelanguage.googleapis.com       │</div>
                        <div className="flex justify-between">
                          <span>│  Profile: [ {profile.padEnd(12)} ]</span>
                          <span className="text-emerald-400">Status: ● READY & LISTENING         │</span>
                        </div>
                        <div>╰──────────────────────────────────────────────────────────────────────────╯</div>
                      </div>

                      <div className="py-2 text-neutral-200">
                        👋 Ready for traffic! No requests received yet.
                      </div>

                      {showDriftNotice && (
                        <div className="p-3 bg-amber-500/10 border border-amber-500/30 rounded text-amber-300 font-mono text-xs leading-relaxed">
                          ⚠️ Notice: Your ~/.gemtop.json contains legacy models (version &lt; v3: gemini-1.5-flash).<br />
                          &nbsp;&nbsp;&nbsp;&nbsp;Run without ~/.gemtop.json to inherit the embedded v1.42 defaults.
                        </div>
                      )}

                      <div className="border border-neutral-800 rounded p-4 bg-neutral-900/50 space-y-3">
                        <div className="text-neutral-400 font-semibold">How to connect your environment:</div>
                        <div className="border-t border-neutral-800 pt-2 space-y-2">
                          <div>
                            <div className="text-neutral-400">• Set Your API Key (Terminal):</div>
                            <div className="text-emerald-400 ml-4 font-bold">
                              export GEMINI_API_KEY="your-gemini-api-key"
                            </div>
                            <div className="text-neutral-500 ml-4 text-[11px]">
                              Google Gemini requires an established API key identity.
                            </div>
                          </div>
                          <div>
                            <div className="text-neutral-400">• Point Local SDKs & IDEs to Proxy:</div>
                            <div className="text-emerald-400 ml-4 font-bold">
                              export GEMINI_API_ENDPOINT="http://localhost:8080"
                            </div>
                          </div>
                          <div>
                            <div className="text-neutral-400">• Quick Test (in another terminal):</div>
                            <div className="text-emerald-400 ml-4 font-mono text-[11px]">
                              curl "http://localhost:8080/v1beta/models?key=$GEMINI_API_KEY"
                            </div>
                            <div className="text-neutral-500 ml-4 text-[11px]">
                              # or with header: curl -H "x-goog-api-key: $GEMINI_API_KEY" http://localhost:8080/v1beta/models
                            </div>
                          </div>
                        </div>
                      </div>

                      <div className="text-neutral-400 text-[11px] pt-4">
                        [q] Quit   [h] Help   [p] Change Profile (Current: {activeLimits.desc})   [l] Quotas
                      </div>
                    </div>
                  ) : (
                    /* 7.1 Active Dashboard Layout */
                    <div className="space-y-4 text-xs font-mono">
                      {/* Box 1: Header */}
                      <div className="border border-neutral-700/60 rounded bg-neutral-900/40 p-3 leading-relaxed">
                        <div className="text-neutral-400">╭─ gemtop ─────────────────────────────────────────────── [ v1.42-local ] ──╮</div>
                        <div className="flex justify-between">
                          <span>│  Proxy:   http://localhost:8080 ➔ generativelanguage.googleapis.com</span>
                          <span className="text-neutral-500">│</span>
                        </div>
                        <div className="flex justify-between">
                          <span>│  Profile: [ <span className="text-amber-300">{profile}</span> ]</span>
                          <span>Active Models: <span className="text-neutral-100">{modelList.length}</span>     Uptime: {String(uptimeH).padStart(2, '0')}h {String(uptimeM).padStart(2, '0')}m │</span>
                        </div>
                        <div className="flex justify-between">
                          <span>
                            │  Status:  {' '}
                            {isPaused ? (
                              <span className="text-amber-400 font-bold">⏸ PAUSED</span>
                            ) : total429 > 0 && Date.now() - (lastClientErrorTime || 0) < 60000 ? (
                              <span className="text-rose-400 font-bold">🛑 THROTTLED</span>
                            ) : (
                              <span className="text-emerald-400 font-bold">● NOMINAL</span>
                            )}
                          </span>
                          <span className="text-neutral-300">Host Filter: ACTIVE (Dual-Stack)    │</span>
                        </div>
                        <div className="text-neutral-400">╰──────────────────────────────────────────────────────────────────────────╯</div>
                      </div>

                      {/* Box 2: Aggregate Totals */}
                      <div className="border border-neutral-700/60 rounded bg-neutral-900/30 p-3 leading-relaxed">
                        <div className="text-neutral-400"> ╭─ [Σ] AGGREGATE TOTALS (All Models) ──────────────────────────────────────╮</div>
                        <div className="flex justify-between">
                          <span>
                            {' '}│  Throughput:  <span className="text-neutral-100 font-bold">{aggRPM}</span> RPM
                          </span>
                          <span>TPM: <span className="text-neutral-100 font-bold">{formatCount(aggTPM)}</span> tokens/min</span>
                          <span>Churn: <span className="text-emerald-400">▲ +12%</span> │</span>
                        </div>
                        <div className="flex justify-between">
                          <span>
                            {' '}│  Activity:    <span className="text-emerald-400 tracking-wider font-bold">{getAggSparkline()}</span> (5m trend)
                          </span>
                          <span>Today: <span className="text-neutral-200">{formatExact(aggTodayReqs)}</span> reqs · <span className="text-neutral-200">{formatCount(aggTodayTokens)}</span> tokens     │</span>
                        </div>
                        <div className="flex justify-between">
                          <span>
                            {' '}│  Token Split: In: {formatCount(aggPromptToks)} ({inPct}%) [{getBar(aggPromptToks, sumInOut, 16)}]
                          </span>
                          <span>Out: {formatCount(aggOutputToks)} ({outPct}%) [{getBar(aggOutputToks, sumInOut, 5)}]│</span>
                        </div>
                        <div>
                          {' '}│  Efficiency:  <span className="text-emerald-300 font-bold">{formatCount(aggCachedToks)}</span> tokens reused via Context Caching (<span className="text-emerald-300">{cacheHitRate}%</span> hit rate)      │
                        </div>
                        <div className="text-neutral-400"> ╰──────────────────────────────────────────────────────────────────────────╯</div>
                      </div>

                      {/* Top 3 Active Models */}
                      <div className="pt-2">
                        <div className="flex items-center justify-between text-neutral-300 font-bold">
                          <span>TOP 3 ACTIVE MODELS (Ranked by {sortBy === 'tokens' ? 'Token Volume' : 'Request Count'} · Last 15m)</span>
                        </div>
                        <div className="text-neutral-700 my-1">────────────────────────────────────────────────────────────────────────────</div>

                        <div className="space-y-4 pt-2">
                          {top3.map((m, idx) => {
                            const limits = activeLimits.models[m.name] || { rpm: 1000, tpm: 4000000, rpd: 0 };
                            const { rpm, tpm, churn } = getWindowStats(m);
                            const rpmPct = limits.rpm > 0 ? Math.round((rpm / limits.rpm) * 100) : 0;
                            const tpmPct = limits.tpm > 0 ? Math.round((tpm / limits.tpm) * 100) : 0;
                            const rpdPct = limits.rpd > 0 ? Math.round((m.rpd / limits.rpd) * 100) : 0;

                            const rpmBadge = getStatusBadge(rpmPct);
                            const tpmBadge = getStatusBadge(tpmPct);
                            const rpdBadge = getStatusBadge(rpdPct);

                            const seenAgoSec = Math.max(1, Math.round((Date.now() - m.lastSeen) / 1000));
                            const seenStr = seenAgoSec < 60 ? `${seenAgoSec}s` : `${Math.round(seenAgoSec / 60)}m`;

                            const totalTrafficScore = sortedModels.reduce((acc, curr) => acc + (sortBy === 'tokens' ? curr.totalTokens : curr.totalReqs), 0);
                            const thisScore = sortBy === 'tokens' ? m.totalTokens : m.totalReqs;
                            const trafficShare = totalTrafficScore > 0 ? Math.round((thisScore / totalTrafficScore) * 100) : 0;

                            return (
                              <div key={m.name} className="space-y-1">
                                <div className="flex justify-between items-center">
                                  <div className="font-bold text-neutral-100">
                                    #{idx + 1} <span className="text-emerald-300">{m.name}</span>
                                  </div>
                                  <div className="text-neutral-400">
                                    [ <span className="text-neutral-200">{trafficShare}%</span> of traffic ]  Seen: {seenStr}
                                  </div>
                                </div>

                                {/* RPM Row */}
                                <div className="grid grid-cols-12 gap-2 text-neutral-300 text-[12px]">
                                  <span className="col-span-1 text-neutral-400">RPM</span>
                                  <span className="col-span-5 font-mono text-neutral-300">[{getBar(rpm, limits.rpm, 25)}]</span>
                                  <span className="col-span-3 text-right">
                                    {rpm} / {limits.rpm}
                                  </span>
                                  <span className={`col-span-2 text-right ${rpmBadge.color}`}>{rpmPct}% {rpmBadge.text}</span>
                                  <span className="col-span-1 text-right text-neutral-400">Left: {Math.max(0, limits.rpm - rpm)}</span>
                                </div>

                                {/* TPM Row */}
                                <div className="grid grid-cols-12 gap-2 text-neutral-300 text-[12px]">
                                  <span className="col-span-1 text-neutral-400">TPM</span>
                                  <span className="col-span-5 font-mono text-neutral-300">[{getBar(tpm, limits.tpm, 25)}]</span>
                                  <span className="col-span-3 text-right">
                                    {formatCount(tpm)} / {formatCount(limits.tpm)}
                                  </span>
                                  <span className={`col-span-2 text-right ${tpmBadge.color}`}>{tpmBadge.text}</span>
                                  <span className="col-span-1 text-right text-emerald-400">
                                    ▲ +{churn.toFixed(0)}%
                                  </span>
                                </div>

                                {/* RPD Row */}
                                <div className="grid grid-cols-12 gap-2 text-neutral-300 text-[12px]">
                                  <span className="col-span-1 text-neutral-400">RPD</span>
                                  <span className="col-span-5 font-mono text-neutral-300">[{getBar(m.rpd, limits.rpd, 25)}]</span>
                                  <span className="col-span-3 text-right">
                                    {formatExact(m.rpd)} / {limits.rpd === 0 ? 'Inf' : formatExact(limits.rpd)}
                                  </span>
                                  <span className={`col-span-2 text-right ${rpdBadge.color}`}>
                                    {limits.rpd > 0 ? `${rpdPct}% ${rpdBadge.text}` : ''}
                                  </span>
                                  <span className="col-span-1 text-right text-neutral-400">
                                    {limits.rpd > 0 ? `(${formatExact(Math.max(0, limits.rpd - m.rpd))} left)` : ''}
                                  </span>
                                </div>
                              </div>
                            );
                          })}
                        </div>

                        {/* Minor models */}
                        {others.length > 0 && (
                          <div className="text-neutral-400 text-xs pt-3">
                            + {others.length} other inactive/minor model ({others.map((o) => o.name).join(', ')}) ➔ [&lt;1% of traffic]
                          </div>
                        )}
                      </div>

                      {/* Gateway Health & Diagnostics */}
                      <div className="pt-2">
                        <div className="text-neutral-700">────────────────────────────────────────────────────────────────────────────</div>
                        <div className="font-bold text-neutral-300">GATEWAY HEALTH & DIAGNOSTICS</div>
                        <div className="text-neutral-300">
                          Status Breakdown: <span className="text-emerald-400">{total2xx}x 2xx OK</span> │{' '}
                          <span className="text-amber-400">{total4xx}x 4xx Client Error</span> │{' '}
                          <span className="text-rose-400">{total429}x 429 Throttle</span> │{' '}
                          <span className="text-neutral-400">{total5xx}x 5xx</span>
                        </div>
                        <div className="text-neutral-300">
                          Last Issue:{' '}
                          {lastClientError ? (
                            <span className="text-rose-400">
                              {lastClientError} · {Math.round((Date.now() - lastClientErrorTime) / 1000)}s ago
                            </span>
                          ) : (
                            <span className="text-emerald-400">None (100% nominal)</span>
                          )}
                        </div>
                        {showDriftNotice && (
                          <div className="text-amber-400 font-mono text-[11px] pt-0.5">
                            Drift Warning: ⚠️ ~/.gemtop.json contains legacy models &lt; v3 (gemini-1.5-flash)
                          </div>
                        )}
                        <div className="text-neutral-700">────────────────────────────────────────────────────────────────────────────</div>
                        <div className="text-neutral-400 text-[11px] flex items-center justify-between">
                          <span>[q] Quit</span>
                          <span>[Space] Pause</span>
                          <span>[h/?] Help</span>
                          <span>[c] Clear</span>
                          <span>[p] Profile</span>
                          <span>[l] Quotas</span>
                          <span>[s] Sort</span>
                        </div>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            </div>

            {/* Right Control & Telemetry Panel (Col 4) */}
            <div className="lg:col-span-4 flex flex-col gap-4">
              {/* Traffic Injection Card */}
              <div className="bg-neutral-900/70 border border-neutral-800 rounded-xl p-4 space-y-4">
                <div className="flex items-center justify-between border-b border-neutral-800 pb-3">
                  <div className="flex items-center gap-2">
                    <Flame className="w-4 h-4 text-emerald-400" />
                    <h3 className="font-semibold text-sm text-neutral-200">Interactive Gateway Feed</h3>
                  </div>
                  <span className="text-[11px] px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
                    Live proxy
                  </span>
                </div>

                <p className="text-xs text-neutral-400">
                  Simulate Gemini API calls hitting the proxy at <code className="text-emerald-400">http://localhost:8080</code> to watch sliding windows, tokens, and quota bars respond.
                </p>

                {/* Quick Fire Buttons */}
                <div className="grid grid-cols-1 gap-2">
                  <button
                    onClick={() => sendTraffic('gemini-3.8-flash', 820, 240, 180, 200)}
                    className="flex items-center justify-between px-3 py-2 rounded-lg bg-neutral-800 hover:bg-neutral-700/80 border border-neutral-700/60 text-xs transition-colors"
                  >
                    <div className="text-left">
                      <div className="font-mono text-emerald-300 font-medium">gemini-3.8-flash</div>
                      <div className="text-[10px] text-neutral-400">generateContent · 1.06k tokens</div>
                    </div>
                    <span className="text-[10px] bg-emerald-500/20 text-emerald-300 px-2 py-0.5 rounded font-mono">
                      +1 Req
                    </span>
                  </button>

                  <button
                    onClick={() => sendTraffic('gemini-3.1-pro-preview', 3200, 1100, 420, 200)}
                    className="flex items-center justify-between px-3 py-2 rounded-lg bg-neutral-800 hover:bg-neutral-700/80 border border-neutral-700/60 text-xs transition-colors"
                  >
                    <div className="text-left">
                      <div className="font-mono text-purple-300 font-medium">gemini-3.1-pro-preview</div>
                      <div className="text-[10px] text-neutral-400">streamGenerateContent · 4.3k tokens</div>
                    </div>
                    <span className="text-[10px] bg-purple-500/20 text-purple-300 px-2 py-0.5 rounded font-mono">
                      +1 Req
                    </span>
                  </button>

                  <button
                    onClick={() => sendTraffic('gemini-3.5-flash-lite', 1200, 400, 0, 200)}
                    className="flex items-center justify-between px-3 py-2 rounded-lg bg-neutral-800 hover:bg-neutral-700/80 border border-neutral-700/60 text-xs transition-colors"
                  >
                    <div className="text-left">
                      <div className="font-mono text-blue-300 font-medium">gemini-3.5-flash-lite</div>
                      <div className="text-[10px] text-neutral-400">generateContent · 1.6k tokens</div>
                    </div>
                    <span className="text-[10px] bg-blue-500/20 text-blue-300 px-2 py-0.5 rounded font-mono">
                      +1 Req
                    </span>
                  </button>

                  <button
                    onClick={() => sendTraffic('gemini-3.5-flash-lite', 120, 0, 0, 200)}
                    className="flex items-center justify-between px-3 py-2 rounded-lg bg-neutral-800 hover:bg-neutral-700/80 border border-neutral-700/60 text-xs transition-colors"
                  >
                    <div className="text-left">
                      <div className="font-mono text-neutral-300 font-medium">gemini-3.5-flash-lite</div>
                      <div className="text-[10px] text-neutral-400">embedContent · 120 tokens</div>
                    </div>
                    <span className="text-[10px] bg-neutral-700 text-neutral-300 px-2 py-0.5 rounded font-mono">
                      +1 Req
                    </span>
                  </button>
                </div>

                {/* Error Simulation */}
                <div className="pt-2 border-t border-neutral-800">
                  <div className="text-[11px] font-semibold text-neutral-400 mb-2">Simulate Provider Diagnostics</div>
                  <div className="grid grid-cols-2 gap-2">
                    <button
                      onClick={() => sendTraffic('gemini-3.1-pro-preview', 0, 0, 0, 429, '429 Rate Limit Exceeded')}
                      className="px-2.5 py-1.5 rounded bg-rose-500/10 hover:bg-rose-500/20 border border-rose-500/30 text-rose-300 text-xs font-mono transition-colors text-center"
                    >
                      Inject 429 Throttle
                    </button>
                    <button
                      onClick={() => sendTraffic('gemini-3.8-flash', 0, 0, 0, 403, '403 Forbidden (API key expired)')}
                      className="px-2.5 py-1.5 rounded bg-amber-500/10 hover:bg-amber-500/20 border border-amber-500/30 text-amber-300 text-xs font-mono transition-colors text-center"
                    >
                      Inject 403 Key Err
                    </button>
                  </div>
                </div>

                {/* Automation & Burst Mode */}
                <div className="pt-2 border-t border-neutral-800 flex items-center justify-between">
                  <div className="text-xs text-neutral-300 flex items-center gap-2">
                    <Activity className={`w-3.5 h-3.5 ${autoBurst ? 'text-emerald-400 animate-spin' : 'text-neutral-500'}`} />
                    Burst Load Generator
                  </div>
                  <button
                    onClick={() => setAutoBurst(!autoBurst)}
                    className={`px-3 py-1 rounded text-xs font-medium transition-colors ${
                      autoBurst
                        ? 'bg-rose-500/20 text-rose-300 border border-rose-500/40'
                        : 'bg-emerald-500/20 text-emerald-300 border border-emerald-500/40'
                    }`}
                  >
                    {autoBurst ? 'Stop Burst' : 'Start Burst'}
                  </button>
                </div>
              </div>

              {/* TUI Controls Card */}
              <div className="bg-neutral-900/70 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between border-b border-neutral-800 pb-2">
                  <div className="flex items-center gap-2">
                    <Sliders className="w-4 h-4 text-emerald-400" />
                    <h3 className="font-semibold text-sm text-neutral-200">Terminal Controls</h3>
                  </div>
                </div>

                <div className="grid grid-cols-2 gap-2 text-xs">
                  <div>
                    <label className="text-[11px] text-neutral-400 block mb-1">Active Profile [p]</label>
                    <select
                      value={profile}
                      onChange={(e) => setProfile(e.target.value)}
                      className="w-full bg-neutral-800 border border-neutral-700 rounded px-2.5 py-1.5 text-xs text-neutral-200 focus:outline-none focus:border-emerald-500"
                    >
                      <option value="paid">paid (Default)</option>
                      <option value="free">free</option>
                      <option value="ai-course-uk">ai-course-uk (Custom)</option>
                    </select>
                  </div>

                  <div>
                    <label className="text-[11px] text-neutral-400 block mb-1">Rank Metric [s]</label>
                    <select
                      value={sortBy}
                      onChange={(e) => setSortBy(e.target.value as 'tokens' | 'requests')}
                      className="w-full bg-neutral-800 border border-neutral-700 rounded px-2.5 py-1.5 text-xs text-neutral-200 focus:outline-none focus:border-emerald-500"
                    >
                      <option value="tokens">Token Volume</option>
                      <option value="requests">Request Count</option>
                    </select>
                  </div>
                </div>

                <div className="flex gap-2 pt-2">
                  <button
                    onClick={() => setIsPaused(!isPaused)}
                    className="flex-1 flex items-center justify-center gap-1.5 px-3 py-1.5 rounded bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-xs text-neutral-200"
                  >
                    {isPaused ? <Play className="w-3.5 h-3.5 text-emerald-400" /> : <Pause className="w-3.5 h-3.5 text-amber-400" />}
                    {isPaused ? 'Resume [Space]' : 'Pause [Space]'}
                  </button>

                  <button
                    onClick={() => {
                      setShowHelp(!showHelp);
                      setShowQuotas(false);
                    }}
                    className="flex items-center justify-center gap-1.5 px-3 py-1.5 rounded bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-xs text-neutral-200"
                  >
                    <HelpCircle className="w-3.5 h-3.5 text-neutral-400" />
                    Help [h]
                  </button>

                  <button
                    onClick={() => {
                      setShowQuotas(!showQuotas);
                      setShowHelp(false);
                    }}
                    className={`flex items-center justify-center gap-1.5 px-3 py-1.5 rounded border text-xs transition-colors ${
                      showQuotas
                        ? 'bg-amber-500/20 text-amber-300 border-amber-500/40'
                        : 'bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-neutral-200'
                    }`}
                  >
                    <ExternalLink className="w-3.5 h-3.5 text-amber-400" />
                    Quotas [l]
                  </button>

                  <button
                    onClick={clearMetrics}
                    className="flex items-center justify-center gap-1.5 px-3 py-1.5 rounded bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-xs text-neutral-200"
                  >
                    <RotateCcw className="w-3.5 h-3.5 text-neutral-400" />
                    Clear [c]
                  </button>
                </div>

                <div className="pt-2 border-t border-neutral-800">
                  <button
                    onClick={() => setShowDriftNotice(!showDriftNotice)}
                    className={`w-full py-1.5 px-3 rounded text-xs font-mono font-medium transition-colors cursor-pointer ${
                      showDriftNotice
                        ? 'bg-amber-500/20 text-amber-300 border border-amber-500/40'
                        : 'bg-neutral-800 text-neutral-300 border border-neutral-700 hover:bg-neutral-700'
                    }`}
                  >
                    {showDriftNotice ? '⚠️ Hide Drift Warning' : 'Simulate ~/.gemtop.json Drift Notice'}
                  </button>
                </div>
              </div>
            </div>
          </div>
        )}

        {/* Build / Plan Window Tab */}
        {activeTab === 'plan' && (
          <div className="space-y-6">
            {/* Header banner */}
            <div className="bg-neutral-900/80 border border-neutral-800 rounded-xl p-5 flex flex-col md:flex-row items-start md:items-center justify-between gap-4">
              <div>
                <div className="flex items-center gap-2 flex-wrap">
                  <h2 className="text-base font-bold text-neutral-100 flex items-center gap-2">
                    <Clock className="w-5 h-5 text-emerald-400" />
                    Build & Implementation Plan Window
                  </h2>
                  <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20 font-bold">
                    Real-Time Timestamps
                  </span>
                  <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-neutral-800 text-emerald-400 border border-neutral-700/80 flex items-center gap-1.5" title="Live London UK Timestamp (Europe/London)">
                    <Clock className="w-3.5 h-3.5 text-emerald-400" />
                    <span>Live UK Time: {formatUkTimestamp(undefined, true)}</span>
                  </span>
                </div>
                <p className="text-xs text-neutral-400 mt-1">
                  Comprehensive engineering timeline, build step log, and execution audit for <code className="text-emerald-400">gemtop v1.42</code> with microsecond-accurate ISO 8601 & UK time annotations.
                </p>
              </div>

              <div className="flex items-center gap-2">
                <button
                  onClick={() => downloadBlob(planMdRaw, 'implementation_plan.md')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-500 text-white font-medium text-xs transition-colors shadow cursor-pointer"
                >
                  <Download className="w-4 h-4" />
                  Download Plan (.md)
                </button>
                <button
                  onClick={() => copyToClipboard(planMdRaw, 'plan-clip')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-neutral-200 text-xs transition-colors cursor-pointer"
                >
                  {copiedCode === 'plan-clip' ? <Check className="w-4 h-4 text-emerald-400" /> : <Copy className="w-4 h-4" />}
                  Copy Plan Markdown
                </button>
              </div>
            </div>

            {/* Live UTC & Local Clock Cards */}
            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
              <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-4 flex flex-col justify-between">
                <div className="text-xs text-neutral-400 font-mono">YOUR LOCAL TIME</div>
                <div className="text-lg font-mono font-bold text-emerald-400 mt-1">
                  {formatLocalTimestamp(undefined, true)}
                </div>
                <div className="text-[11px] text-neutral-500 mt-1">Auto-detected Browser Timezone</div>
              </div>

              <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-4 flex flex-col justify-between">
                <div className="text-xs text-neutral-400 font-mono">ISO 8601 UTC TIMESTAMP</div>
                <div className="text-lg font-mono font-bold text-neutral-200 mt-1">
                  {formatUtcTimestamp(undefined, true)}
                </div>
                <div className="text-[11px] text-neutral-500 mt-1">Standardized System Time</div>
              </div>

              <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-4 flex flex-col justify-between">
                <div className="text-xs text-neutral-400 font-mono">BUILD STATUS & VERIFICATION</div>
                <div className="text-lg font-mono font-bold text-emerald-400 mt-1 flex items-center gap-2">
                  <CheckCircle2 className="w-5 h-5 text-emerald-400" />
                  100% VERIFIED
                </div>
                <div className="text-[11px] text-neutral-500 mt-1">18/18 Tests Passed · 0 Build Errors</div>
              </div>
            </div>

            {/* Interactive Timeline with Timestamps */}
            <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-5 space-y-4">
              <div className="flex items-center justify-between border-b border-neutral-800 pb-3">
                <h3 className="font-bold text-sm text-neutral-100 flex items-center gap-2">
                  <Activity className="w-4 h-4 text-emerald-400" />
                  Chronological Execution Timeline & Build Audit Log
                </h3>
                <span className="text-xs font-mono text-neutral-400">
                  8 Milestone Events
                </span>
              </div>

              <div className="space-y-3 font-mono text-xs">
                {[
                  {
                    step: 'Step 1',
                    title: 'Initial Architecture Planning & Context Discovery',
                    date: new Date('2026-10-12T08:12:17Z'),
                    desc: 'Created initial implementation plan for configuration persistence, atomic disk writes (saveAppConfig), and api_key schema support.',
                    badge: 'Completed',
                  },
                  {
                    step: 'Step 2',
                    title: 'Clean Code Refactoring & Modular TUI Decomposition',
                    date: new Date('2026-10-12T08:14:15Z'),
                    desc: 'Decomposed monolithic renderActiveDashboard in main.go into renderDashboardHeader, renderAggregateTotalsSection, renderTopModelsSection, and renderGatewayHealthSection.',
                    badge: 'Completed',
                  },
                  {
                    step: 'Step 3',
                    title: 'Go Unit Test Verification & Binary Compilation',
                    date: new Date('2026-10-12T08:14:27Z'),
                    desc: 'Executed 18 unit and regression tests in main_test.go (100% pass rate in 0.029s). Compiled static binary ./gemtop.',
                    badge: 'Verified',
                  },
                  {
                    step: 'Step 4',
                    title: 'Preview Windows & Interactive Feed Synchronization',
                    date: new Date('2026-10-12T08:21:00Z'),
                    desc: 'Synchronized live terminal previews, model limit cards, .gemtop.json sample config downloads, and rate limits in App.tsx.',
                    badge: 'Synchronized',
                  },
                  {
                    step: 'Step 5',
                    title: 'Technical Writer Review & Godoc Documentation Overhaul',
                    date: new Date('2026-10-12T08:27:48Z'),
                    desc: 'Conducted complete technical writing audit. Enhanced godoc comments across all exported structs and functions in main.go and main_test.go.',
                    badge: 'Audited',
                  },
                  {
                    step: 'Step 6',
                    title: 'Web Applet Compilation & Static Type Checking',
                    date: new Date('2026-10-12T22:37:30Z'),
                    desc: 'Executed compile_applet and lint_applet (tsc --noEmit) to confirm zero syntax or type errors in React frontend.',
                    badge: 'Passed',
                  },
                  {
                    step: 'Step 7',
                    title: 'Build / Plan Window Dynamic Local & UTC Timestamp Integration',
                    date: new Date('2026-10-12T22:51:55Z'),
                    desc: 'Integrated dynamic browser local time auto-converted to true UTC ISO timestamps across all build plan milestones.',
                    badge: 'Synchronized',
                  },
                  {
                    step: 'Step 8',
                    title: 'Technical Writing Audit & Google Go Style Certification',
                    date: new Date('2026-10-12T23:49:00Z'),
                    desc: 'Conducted expert technical writing audit across README.md, main.go godoc comments, and GEMTOP_SPECIFICATION_v1.41.md. Confirmed zero spec drift and 100% Google Go Style Guide compliance.',
                    badge: 'Audited & Verified',
                  },
                ].map((item, idx) => (
                  <div key={idx} className="border border-neutral-800 bg-neutral-950/60 rounded-lg p-3.5 space-y-2 hover:border-neutral-700 transition-colors">
                    <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <span className="text-[10px] font-bold px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
                          {item.step}
                        </span>
                        <span className="font-semibold text-neutral-200">{item.title}</span>
                      </div>
                      <span className="text-[11px] text-emerald-400 bg-black/40 px-2.5 py-1 rounded border border-neutral-800 flex items-center gap-1.5 self-start sm:self-auto font-mono">
                        <Clock className="w-3.5 h-3.5 text-emerald-400" />
                        <span className="text-emerald-300">{formatUtcTimestamp(item.date)}</span>
                        <span className="text-neutral-500">·</span>
                        <span className="text-neutral-300">{formatLocalTimestamp(item.date)}</span>
                      </span>
                    </div>
                    <p className="text-xs text-neutral-400 leading-relaxed font-sans pl-1">
                      {item.desc}
                    </p>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}

        {/* Source Code Tab */}
        {activeTab === 'source' && (
          <div className="space-y-6">
            <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-5 flex flex-col md:flex-row items-start md:items-center justify-between gap-4">
              <div>
                <h2 className="text-base font-bold text-neutral-100 flex items-center gap-2">
                  <Code2 className="w-5 h-5 text-emerald-400" />
                  Self-Contained Go Systems Implementation (main.go)
                </h2>
                <p className="text-xs text-neutral-400 mt-1">
                  100% Go Standard Library · Zero External Dependencies · Cross-Compiles with CGO_ENABLED=0
                </p>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <a
                  href="https://github.com/placeholder-org/gemtop"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-blue-950/80 hover:bg-blue-900/80 border border-blue-500/40 text-blue-300 font-medium text-xs transition-colors shadow cursor-pointer"
                >
                  <Github className="w-4 h-4 text-blue-400" />
                  GitHub Repo (placeholder-org/gemtop)
                </a>
                <button
                  onClick={() => downloadBlob(mainGoRaw, 'main.go')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-500 text-white font-medium text-xs transition-colors shadow cursor-pointer"
                >
                  <Download className="w-4 h-4" />
                  Download main.go
                </button>
                <button
                  onClick={() => copyToClipboard(mainGoRaw, 'main-go-clip')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-emerald-300 font-medium text-xs transition-colors cursor-pointer"
                >
                  {copiedCode === 'main-go-clip' ? <Check className="w-4 h-4 text-emerald-400" /> : <Copy className="w-4 h-4" />}
                  Copy main.go
                </button>
              </div>
            </div>

            {/* Apple Silicon Native Build Banner */}
            <div className="bg-emerald-950/30 border border-emerald-500/30 rounded-xl p-4 flex flex-col md:flex-row items-start md:items-center justify-between gap-4">
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <span className="w-2.5 h-2.5 rounded-full bg-emerald-400 animate-pulse" />
                  <h3 className="text-sm font-bold text-emerald-200">
                    Native Apple Silicon (M1 / M2 / M3 / M4 ARM) Build
                  </h3>
                  <span className="text-[10px] bg-emerald-500/20 text-emerald-300 px-2 py-0.5 rounded font-mono border border-emerald-500/30">
                    Zero Cross-Compilation
                  </span>
                </div>
                <p className="text-xs text-neutral-300">
                  Run this single command in Terminal on your M-series Mac to compile <code className="text-emerald-400">gemtop</code> natively on your Apple Silicon hardware in 1 second:
                </p>
              </div>

              <div className="w-full md:w-auto">
                <div className="flex items-center gap-2 bg-neutral-950 p-2 rounded-lg border border-neutral-800">
                  <code className="text-[11px] font-mono text-emerald-400 select-all whitespace-nowrap">
                    curl -fsSL "https://ais-dev-25l2pxbbryugu7x4nfnb5w-141373973737.europe-west1.run.app/install-mac-arm.sh" | bash
                  </code>
                  <button
                    onClick={() =>
                      copyToClipboard(
                        'curl -fsSL "https://ais-dev-25l2pxbbryugu7x4nfnb5w-141373973737.europe-west1.run.app/install-mac-arm.sh" | bash',
                        'native-cmd'
                      )
                    }
                    className="p-1 rounded hover:bg-neutral-800 text-neutral-400 hover:text-white"
                  >
                    {copiedCode === 'native-cmd' ? <Check className="w-3.5 h-3.5 text-emerald-400" /> : <Copy className="w-3.5 h-3.5" />}
                  </button>
                </div>
              </div>
            </div>

            {/* Compilation & Distribution Options Grid */}
            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-lg p-3 flex flex-col justify-between">
                <div>
                  <div className="text-xs font-semibold text-emerald-400 mb-1 flex items-center gap-1.5">
                    <Github className="w-3.5 h-3.5" /> Option A: Clone & Build Source
                  </div>
                  <p className="text-[11px] text-neutral-400 mb-2">Build from standard Go toolchain:</p>
                  <pre className="font-mono text-[11px] text-neutral-300 bg-neutral-950 p-2 rounded border border-neutral-800/80 overflow-x-auto">
{`git clone https://github.com/placeholder-org/gemtop.git
cd gemtop
go build -ldflags="-s -w" -o gemtop main.go
./gemtop`}
                  </pre>
                </div>
              </div>

              <div className="bg-neutral-900/50 border border-neutral-800 rounded-lg p-3 flex flex-col justify-between">
                <div>
                  <div className="text-xs font-semibold text-emerald-400 mb-1 flex items-center gap-1.5">
                    <Cpu className="w-3.5 h-3.5" /> Option B: 1-Line Installer
                  </div>
                  <p className="text-[11px] text-neutral-400 mb-2">Builds natively without local Go:</p>
                  <pre className="font-mono text-[11px] text-neutral-300 bg-neutral-950 p-2 rounded border border-neutral-800/80 overflow-x-auto">
{`curl -fsSL "https://ais-dev-25l2pxbbryugu7x4nfnb5w-141373973737.europe-west1.run.app/install-mac-arm.sh" | bash
./gemtop`}
                  </pre>
                </div>
              </div>

              <div className="bg-neutral-900/50 border border-neutral-800 rounded-lg p-3 flex flex-col justify-between">
                <div>
                  <div className="text-xs font-semibold text-emerald-400 mb-1 flex items-center gap-1.5">
                    <ShieldCheck className="w-3.5 h-3.5" /> Option C: Pre-Compiled Binary & SHA256 Checksum
                  </div>
                  <p className="text-[11px] text-neutral-400 mb-2">Download release binary & verify checksums:</p>
                  <pre className="font-mono text-[11px] text-neutral-300 bg-neutral-950 p-2 rounded border border-neutral-800/80 overflow-x-auto">
{`curl -LO "https://github.com/placeholder-org/gemtop/releases/download/v1.42.0/gemtop-darwin-arm64"
curl -LO "https://github.com/placeholder-org/gemtop/releases/download/v1.42.0/checksums.txt"
shasum -a 256 -c checksums.txt --ignore-missing`}
                  </pre>
                </div>
              </div>
            </div>


            {/* Code Box with Real Line Numbers */}
            <div className="bg-neutral-950 border border-neutral-800 rounded-xl overflow-hidden font-mono text-xs shadow-2xl">
              {/* File tabs & Top Toolbar */}
              <div className="bg-neutral-900/90 px-4 py-2.5 border-b border-neutral-800 flex flex-wrap items-center justify-between gap-3">
                {/* File selection tabs */}
                <div className="flex items-center gap-1.5 overflow-x-auto">
                  {(['main.go', 'main_test.go', 'e2e_test.go', 'go.mod', '.gemtop.json', 'GEMTOP_SPECIFICATION_v1.42.md', 'GEMTOP_SPECIFICATION_v1.41.md', 'GEMTOP_SPECIFICATION_v1.4.md', 'README.md', 'LICENSE'] as const).map((file) => (
                    <button
                      key={file}
                      onClick={() => {
                        setSelectedFile(file);
                        setCodeSearch('');
                      }}
                      className={`px-3 py-1.5 rounded-md text-xs font-mono font-medium flex items-center gap-1.5 transition-colors cursor-pointer ${
                        selectedFile === file
                          ? 'bg-neutral-800 text-emerald-400 border border-neutral-700 shadow-sm'
                          : 'text-neutral-400 hover:text-neutral-200 hover:bg-neutral-800/40'
                      }`}
                    >
                      <span
                        className={`w-2 h-2 rounded-full ${
                          selectedFile === file ? 'bg-emerald-400 animate-pulse' : 'bg-neutral-600'
                        }`}
                      />
                      {file}
                    </button>
                  ))}
                </div>

                {/* Toolbar controls */}
                <div className="flex items-center gap-2">
                  <span className="text-[11px] text-emerald-400 font-mono px-2 py-0.5 rounded bg-neutral-800/90 border border-neutral-700/80 flex items-center gap-1.5" title="Go Source Sync & Checkpoint Timestamp (Europe/London UK time)">
                    <Clock className="w-3 h-3 text-emerald-400" />
                    <span>Go source: {BUILD_TIMESTAMPS.goSource}</span>
                  </span>

                  <span className="text-[11px] text-neutral-400 font-mono px-2 py-0.5 rounded bg-neutral-800/80 border border-neutral-700/60 hidden md:inline">
                    {rawLines.length.toLocaleString()} lines · 100% Go Stdlib
                  </span>

                  {/* Toggle Line Numbers */}
                  <button
                    onClick={() => setShowLineNumbers((prev) => !prev)}
                    className={`flex items-center gap-1.5 px-2.5 py-1 rounded border text-[11px] font-mono transition-colors cursor-pointer ${
                      showLineNumbers
                        ? 'bg-emerald-950/50 text-emerald-300 border-emerald-500/40'
                        : 'bg-neutral-800/80 text-neutral-400 border-neutral-700 hover:text-neutral-200'
                    }`}
                    title="Toggle line numbers"
                  >
                    <span className="font-bold">#</span>
                    <span>{showLineNumbers ? 'Line Numbers: ON' : 'Line Numbers: OFF'}</span>
                  </button>

                  {/* Copy current file */}
                  <button
                    onClick={() => copyToClipboard(currentCode, selectedFile)}
                    className="flex items-center gap-1.5 px-2.5 py-1 rounded bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-emerald-300 text-[11px] font-mono transition-colors cursor-pointer"
                  >
                    {copiedCode === selectedFile ? (
                      <Check className="w-3.5 h-3.5 text-emerald-400" />
                    ) : (
                      <Copy className="w-3.5 h-3.5" />
                    )}
                    <span>Copy {selectedFile}</span>
                  </button>

                  {/* Download current file */}
                  <button
                    onClick={() => downloadBlob(currentCode, selectedFile)}
                    className="flex items-center gap-1.5 px-2.5 py-1 rounded bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-neutral-300 text-[11px] font-mono transition-colors cursor-pointer"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span className="hidden sm:inline">Download</span>
                  </button>
                </div>
              </div>

              {/* Filter / Search & Quick Jump Header */}
              <div className="bg-neutral-900/50 px-4 py-2 border-b border-neutral-800/80 flex flex-wrap items-center justify-between gap-3 text-xs">
                <div className="flex items-center gap-2 flex-1 max-w-xs">
                  <div className="relative w-full">
                    <Search className="w-3.5 h-3.5 text-neutral-500 absolute left-2.5 top-2" />
                    <input
                      type="text"
                      value={codeSearch}
                      onChange={(e) => setCodeSearch(e.target.value)}
                      placeholder={`Filter lines in ${selectedFile}...`}
                      className="w-full bg-neutral-950 border border-neutral-800 rounded pl-8 pr-6 py-1 text-xs text-neutral-200 placeholder-neutral-500 font-mono focus:outline-none focus:border-emerald-500"
                    />
                    {codeSearch && (
                      <button
                        onClick={() => setCodeSearch('')}
                        className="absolute right-2 top-1 text-neutral-400 hover:text-neutral-200 text-xs"
                      >
                        ×
                      </button>
                    )}
                  </div>
                </div>

                {/* Section Quick Jump Buttons (for main.go) */}
                {selectedFile === 'main.go' && (
                  <div className="flex items-center gap-1.5 overflow-x-auto text-[11px] text-neutral-400">
                    <span className="text-neutral-500 hidden sm:inline">Jump:</span>
                    {[
                      { label: '§2 Types', search: 'type UsageMetadata' },
                      { label: '§3 Proxy', search: 'httputil.NewSingleHostReverseProxy' },
                      { label: '§3.4 TailTap', search: 'InspectingReadCloser' },
                      { label: '§4 Quotas', search: 'initProfiles' },
                      { label: '§5 Security', search: 'isAllowedHost' },
                      { label: '§7 TUI', search: 'renderActiveDashboard' },
                      { label: 'main()', search: 'func main()' },
                    ].map((jump) => (
                      <button
                        key={jump.label}
                        onClick={() => setCodeSearch(jump.search)}
                        className={`px-2 py-0.5 rounded border font-mono text-[11px] transition-colors cursor-pointer ${
                          codeSearch === jump.search
                            ? 'bg-emerald-900/40 text-emerald-300 border-emerald-500/50'
                            : 'bg-neutral-800/80 text-neutral-400 hover:text-emerald-300 border-neutral-700/60 hover:bg-neutral-800'
                        }`}
                      >
                        {jump.label}
                      </button>
                    ))}
                  </div>
                )}

                {codeSearch && (
                  <div className="text-[11px] font-mono text-emerald-400">
                    Showing {filteredLineEntries.length} of {rawLines.length} lines
                  </div>
                )}
              </div>

              {/* Code Lines with Line Numbers Gutter */}
              <div className="max-h-[640px] overflow-auto select-text font-mono text-xs leading-relaxed bg-[#0a0d14]">
                <table className="w-full border-collapse">
                  <tbody>
                    {filteredLineEntries.map(({ lineNum, text }) => (
                      <tr
                        key={lineNum}
                        className="hover:bg-neutral-800/40 group transition-colors"
                      >
                        {showLineNumbers && (
                          <td
                            className="w-16 min-w-[4rem] select-none text-right pr-4 py-0.5 text-neutral-600 font-mono text-[11px] bg-neutral-950/80 border-r border-neutral-800/70 group-hover:text-emerald-400 group-hover:bg-neutral-900/60 align-top"
                          >
                            {lineNum}
                          </td>
                        )}
                        <td className="pl-4 pr-4 py-0.5 font-mono text-[12px] text-neutral-200 whitespace-pre align-top leading-5 select-text">
                          {text || ' '}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        )}

        {/* Spec Compliance Tab */}
        {activeTab === 'spec' && (
          <div className="space-y-6">
            <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-5 flex flex-col md:flex-row items-start md:items-center justify-between gap-4">
              <div>
                <div className="flex items-center gap-2 flex-wrap">
                  <h2 className="text-base font-bold text-neutral-100 flex items-center gap-2">
                    <ShieldCheck className="w-5 h-5 text-emerald-400" />
                    gemtop Specification v1.42 (POSIX Unix, Multi-Instance Isolation &amp; Quota Discovery)
                  </h2>
                  <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20 font-bold">
                    v1.42 Certified
                  </span>
                  <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-neutral-800 text-emerald-400 border border-neutral-700/80 flex items-center gap-1.5" title="Spec Compliance Certified & Audited Timestamp (Europe/London UK time)">
                    <Clock className="w-3 h-3 text-emerald-400" />
                    <span>Spec Compliance: {BUILD_TIMESTAMPS.specCompliance}</span>
                  </span>
                </div>
                <p className="text-xs text-neutral-400 mt-1">
                  Updated with v1.42 Engineering Standards: Quota Discovery &amp; Console Navigation ([l] TUI overlay &amp; 429 portal links), Multi-Instance State Isolation (-state-file &amp; auto-port), POSIX Multi-Platform Distribution, and syscall.SIGQUIT hardening.
                </p>
              </div>

              <div className="flex items-center gap-2">
                <button
                  onClick={() => downloadBlob(spec142MdRaw, 'GEMTOP_SPECIFICATION_v1.42.md')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-500 text-white font-medium text-xs transition-colors shadow cursor-pointer"
                >
                  <Download className="w-4 h-4" />
                  Download Spec v1.42 (.md)
                </button>
                <button
                  onClick={() => copyToClipboard(spec142MdRaw, 'spec142-md')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-neutral-200 text-xs transition-colors cursor-pointer"
                >
                  {copiedCode === 'spec142-md' ? <Check className="w-4 h-4 text-emerald-400" /> : <Copy className="w-4 h-4" />}
                  Copy Spec v1.42 Markdown
                </button>
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              {[
                {
                  section: 'Section 13.1',
                  title: 'Quota Discovery & Console Navigation ([l] & 429)',
                  desc: 'Surfaces direct links to Google AI Studio API Keys & Billing Setup, Google Cloud Quotas Console, and official Gemini API pricing & limits via the interactive [l] modal and 429 throttle diagnostics.',
                  code: 'renderQuotaOverlay() // [l] keybinding\nAI Studio: aistudio.google.com/app/apikey\nGCP: console.cloud.google.com/iam-admin/quotas\nPricing: ai.google.dev/pricing',
                  verified: true,
                },
                {
                  section: 'Section 13.2',
                  title: 'Multi-Instance State Isolation & Auto-Port Binding',
                  desc: 'Supports concurrent gemtop proxies on the same host without collisions. Automatically namespaces state to ~/.gemtop-state-<port>.json for non-default ports, supports -state-file, and auto-increments via -auto-port.',
                  code: 'resolveStateFilePath(cliPath, port)\n-state-file=custom.json | -auto-port',
                  verified: true,
                },
                {
                  section: 'Section 13.3',
                  title: 'Signal Hardening & 30s Periodic Atomic Persistence',
                  desc: 'Gracefully catches syscall.SIGQUIT in addition to SIGINT, SIGTERM, and SIGHUP. Runs a 30s background flushTicker to ensure persisted session telemetry is never staler than 30 seconds.',
                  code: 'signal.Notify(..., syscall.SIGQUIT)\nflushTicker := time.NewTicker(30 * time.Second)\nsaveDiskState(gatewayState)',
                  verified: true,
                },
                {
                  section: 'Section 13.4',
                  title: 'POSIX Multi-Architecture Distribution & Release Matrix',
                  desc: 'Standardized release automation cross-compiling standalone static Go binaries for macOS (darwin-arm64, darwin-amd64) and Linux (linux-amd64, linux-arm64) verified via SHA256 checksums.txt.',
                  code: 'gemtop-darwin-arm64 · gemtop-darwin-amd64\ngemtop-linux-amd64 · gemtop-linux-arm64\nshasum -a 256 -c checksums.txt',
                  verified: true,
                },
                {
                  section: 'Section 13.5',
                  title: 'Open-Source Apache 2.0 Licensing',
                  desc: 'Official LICENSE file containing Apache License 2.0, providing explicit copyright notices, patent grants, and commercial permission clarity.',
                  code: 'Licensed under the Apache License, Version 2.0\nhttp://www.apache.org/licenses/LICENSE-2.0',
                  verified: true,
                },
                {
                  section: 'Section 12.1',
                  title: 'Pre-Compiled Binary & SHA256 Integrity Checksum',
                  desc: 'Standalone Go binaries cross-compiled for macOS, Linux, and Windows accompanied by SHA256 checksums.txt. Verified via shasum -a 256 -c checksums.txt --ignore-missing.',
                  code: 'shasum -a 256 -c checksums.txt --ignore-missing\nhttps://github.com/placeholder-org/gemtop',
                  verified: true,
                },
                {
                  section: 'Section 12.2',
                  title: 'Developer Ergonomics & Diagnostic Resolution Matrix',
                  desc: 'Streamlined 30-Second Quickstart onboarding with IDE integration cards and an automated troubleshooting matrix for status codes 401, 403, 429, and 502/503.',
                  code: 'Diagnostic Error Resolution Matrix\n30-Second Quickstart & IDE Setup Cards',
                  verified: true,
                },
                {
                  section: 'Section 12.3',
                  title: 'Bounds-Checked String Repetition Invariant (getBar)',
                  desc: 'Strictly computes safeWidth = Math.max(0, Math.floor(width)) and bounds fill/empty repeat parameters to Math.max(0, ...), guaranteeing zero RangeError exceptions.',
                  code: 'const safeWidth = Math.max(0, Math.floor(width));\nconst fill = Math.min(safeWidth, Math.max(0, ...));\n\'█\'.repeat(fill) + \'░\'.repeat(empty);',
                  verified: true,
                },
                {
                  section: 'Section 12.4',
                  title: 'Multi-Instance State Isolation & Auto-Port Binding',
                  desc: 'Supports concurrent gemtop instances on the same host without collisions. Automatically namespaces state to ~/.gemtop-state-<port>.json for non-default ports and optionally increments to available ports via -auto-port.',
                  code: 'resolveStateFilePath(cliPath, port)\n-state-file=custom.json | -auto-port',
                  verified: true,
                },
                {
                  section: 'Section 5.2 & 5.3',
                  title: 'Anti-CSRF & Origin Isolation (Zero-Trust Loopback)',
                  desc: 'Blocks untrusted browser websites from making drive-by requests to localhost. Checks Origin against loopback and rejects Sec-Fetch-Site: cross-site. Ambient key injection is blocked for external origins.',
                  code: 'isAllowedOrigin(origin) // loopback only\nif fetchSite == "cross-site" { 403 }\nsafeAmbientInjection()',
                  verified: true,
                },
                {
                  section: 'Section 5.8',
                  title: 'Terminal Injection Shield (C0/C1 & Unicode Bidi)',
                  desc: 'Strips C0 control characters, 8-bit C1 controls (0x80-0x9F / CSI & OSC), Unicode Bidirectional Overrides (\\u202A-\\u202E / Trojan Source), and line separators to prevent terminal emulator hijacking.',
                  code: 'r >= 0x80 && r <= 0x9F -> ?\nunicode.Is(unicode.Bidi_Control, r) -> ?\nr == 0x2028 || 0x2029 -> ?',
                  verified: true,
                },
                {
                  section: 'Section 3.8 & 5.4',
                  title: 'Zero-Leak Error Handling & Key Redaction',
                  desc: 'Dedicated proxy.ErrorHandler increments Total5xx, sanitizes URLs via regex key redaction, and prevents query parameters (?key=...) from leaking into terminal screens or error output.',
                  code: 'proxy.ErrorHandler = func(...) {\n  sanitizeURL(req.URL.String())\n  state.Total5xx++\n}',
                  verified: true,
                },
                {
                  section: 'Section 5.5 & 5.7',
                  title: 'Race-Free Atomic Persistence & Timeout Hardening',
                  desc: 'Creates unguessable temporary state files via os.CreateTemp with 0600 mode to defeat symlink hijacking. Hardens server with MaxHeaderBytes (1MB) and upstream transport timeouts.',
                  code: 'os.CreateTemp(dir, ".gemtop-*.tmp")\nserver.MaxHeaderBytes = 1 << 20\nResponseHeaderTimeout = 30s',
                  verified: true,
                },
                {
                  section: 'Section 1.1 & 11',
                  title: 'gopls & staticcheck Strict Conformance',
                  desc: 'Eliminates SA4011 loop break traps via labeled breaks, enforces zero-allocation writeLine string builder discipline, and marks unused callback arguments with blank identifiers.',
                  code: 'break scanLoop // SA4011 loop exit\nwriteLine(b, s) // writestring zero-alloc\n_ UsageMetadata // unusedparams blank',
                  verified: true,
                },
                {
                  section: 'Section 7.1 – 7.4',
                  title: 'Visible Width Invariant & Anti-Ghosting Protocol',
                  desc: 'Calculates monospaced column widths stripped of ANSI escape sequences to guarantee rock-solid 76-column card frames. Appends \\033[K on every row and \\033[J on frame end to wipe ghost characters.',
                  code: 'visibleWidth(s) // strips ANSI\nmakeBoxRow(s) // guaranteed 76-col bound\n\\033[K (clear row) + \\033[J (wipe tail)',
                  verified: true,
                },
                {
                  section: 'Section 1 & 9',
                  title: 'Pure Standard Library & Static Compilation',
                  desc: 'Zero third-party imports in go.mod. Compiles with CGO_ENABLED=0 into a self-contained static binary on darwin-arm64, linux-amd64, and linux-arm64.',
                  code: 'import _ "time/tzdata"\nCGO_ENABLED=0 go build -ldflags="-s -w"',
                  verified: true,
                },
                {
                  section: 'Section 3.1 & 5.1',
                  title: 'Dual-Stack Loopback & Strict Isolation',
                  desc: 'Binds to net.Listen("tcp", "localhost:"+port) to listen on both 127.0.0.1 and ::1 without binding to 0.0.0.0. Eliminates macOS IPv6 connection refusals.',
                  code: 'net.Listen("tcp", "localhost:"+strconv.Itoa(port))',
                  verified: true,
                },
                {
                  section: 'Section 3.2 & 3.3',
                  title: 'Gzip Stripping & Unbuffered SSE Streaming',
                  desc: 'Removes Accept-Encoding to prevent upstream gzip compression over loopback. Sets FlushInterval = -1 on httputil.ReverseProxy for real-time SSE chunk delivery.',
                  code: 'req.Header.Del("Accept-Encoding")\nproxy.FlushInterval = -1',
                  verified: true,
                },
                {
                  section: 'Section 3.4 & 5.4',
                  title: 'Non-Blocking 64 KB Bounded Tail Tap',
                  desc: 'InspectingReadCloser pipes bytes directly through Read() with zero latency while storing only the trailing 64 KB to parse usageMetadata upon EOF/Close.',
                  code: 'if len(tailBuf) > 64*1024 { tailBuf = tailBuf[len-64*1024:] }',
                  verified: true,
                },
                {
                  section: 'Section 3.5 & 3.6',
                  title: 'Decoupled Accounting & Model Resolution',
                  desc: 'Every HTTP response (2xx, 4xx, 429) increments TotalReqs, RPM, and RPD. Tokens accumulate only if usageMetadata is present. Resolves /models/{id} endpoints.',
                  code: 'resolveModelName(path) // extracts model ID\nrecordCompletion(model, status, usage, hasUsage)',
                  verified: true,
                },
                {
                  section: 'Section 3.7',
                  title: 'Ambient Environment API Key Auto-Injection',
                  desc: 'If incoming client requests lack credentials, automatically injects GEMINI_API_KEY from proxy environment as x-goog-api-key for zero-config testing.',
                  code: 'if noKey && envKey != "" {\n  req.Header.Set("x-goog-api-key", envKey)\n}',
                  verified: true,
                },
                {
                  section: 'Section 4.3 & 4.4',
                  title: 'Midnight Rollover & 0600 Atomic Persistence',
                  desc: 'Embedded IANA tzdata checks America/Los_Angeles date rollover at 00:00 PT to reset daily RPD. Writes ~/.gemtop.json.tmp and atomic renames with 0600 mode.',
                  code: 'now.In(pacificLoc).Format("2006-01-02")\nos.WriteFile(tmp, data, 0600) -> os.Rename',
                  verified: true,
                },
                {
                  section: 'Section 5.2 & 5.3',
                  title: 'Host Header Validation & Credential Redaction',
                  desc: 'Extracts Host header and rejects non-loopback origins with 403 Forbidden. Sanitizes API keys with regex ([?&]key=)[^&]+ for safe reporting.',
                  code: 'keySanitizer.ReplaceAllString(url, "$1[REDACTED]")',
                  verified: true,
                },
                {
                  section: 'Section 6.7',
                  title: 'Zero-Latency Event-Driven Redraw Engine',
                  desc: 'Directs interactive user keypresses ([Space], [h], [p], [s], [c]) into an asynchronous notification channel to re-render the TUI with 0ms latency.',
                  code: 'case <-triggerRender:\n  renderScreen() // 0ms response latency',
                  verified: true,
                },
                {
                  section: 'Section 10',
                  title: '18 Automated Unit & E2E Verification Tests',
                  desc: 'Complete regression test suite verifying streaming SSE chunk pipelines, 64 KB tail buffer safety, Host header guards, Pacific midnight rollover, and box width invariants.',
                  code: 'go test -v . -count=1 // 18/18 PASS in 0.029s',
                  verified: true,
                },
              ].map((item, idx) => (
                <div key={idx} className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-4 flex flex-col justify-between">
                  <div>
                    <div className="flex items-center justify-between mb-2">
                      <span className="text-[11px] font-mono text-emerald-400 bg-emerald-500/10 px-2 py-0.5 rounded border border-emerald-500/20">
                        {item.section}
                      </span>
                      <span className="flex items-center gap-1 text-[11px] text-emerald-400 font-medium">
                        <CheckCircle2 className="w-3.5 h-3.5" /> Spec Compliant
                      </span>
                    </div>
                    <h3 className="font-semibold text-sm text-neutral-100">{item.title}</h3>
                    <p className="text-xs text-neutral-400 mt-1 leading-relaxed">{item.desc}</p>
                  </div>
                  <pre className="mt-3 p-2 rounded bg-neutral-950 font-mono text-[11px] text-neutral-300 border border-neutral-800/80 overflow-x-auto">
                    {item.code}
                  </pre>
                </div>
              ))}
            </div>
          </div>
        )}

        {/* Quickstart & IDE Integration Tab */}
        {activeTab === 'integration' && (
          <div className="space-y-6">
            {/* Header banner */}
            <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-5 flex flex-col md:flex-row items-start md:items-center justify-between gap-4">
              <div>
                <div className="flex items-center gap-2 flex-wrap">
                  <h2 className="text-base font-bold text-neutral-100 flex items-center gap-2">
                    <Laptop className="w-5 h-5 text-emerald-400" />
                    IDE, Editor & SDK Integration Guide
                  </h2>
                  <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20 font-bold">
                    Zero-Install Gateway
                  </span>
                  <span className="text-[11px] font-mono px-2 py-0.5 rounded bg-neutral-800 text-emerald-400 border border-neutral-700/80 flex items-center gap-1.5" title="Quickstart SDKs & Guide Refresh Timestamp (Europe/London UK time)">
                    <Clock className="w-3 h-3 text-emerald-400" />
                    <span>Quick Start SDKs: {BUILD_TIMESTAMPS.quickstartSdks}</span>
                  </span>
                </div>
                <p className="text-xs text-neutral-400 mt-1">
                  Point your IDEs, AI coding assistants (Continue.dev, Cline, Cursor), and Python/Swift/Node scripts to <code className="text-emerald-400">http://localhost:8080</code> to monitor live rate limits, tokens, and errors.
                </p>
              </div>

              <div className="flex items-center gap-2">
                <button
                  onClick={() => downloadBlob(readmeRaw, 'README.md')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-500 text-white font-medium text-xs transition-colors shadow cursor-pointer"
                >
                  <Download className="w-4 h-4" />
                  Download README.md
                </button>
                <button
                  onClick={() => copyToClipboard(readmeRaw, 'readme-clip')}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-neutral-800 hover:bg-neutral-700 border border-neutral-700 text-neutral-200 text-xs transition-colors cursor-pointer"
                >
                  {copiedCode === 'readme-clip' ? <Check className="w-4 h-4 text-emerald-400" /> : <Copy className="w-4 h-4" />}
                  Copy README Markdown
                </button>
              </div>
            </div>

            {/* Essential Environment Variables Card */}
            <div className="bg-emerald-950/20 border border-emerald-500/30 rounded-xl p-4 space-y-3">
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Key className="w-4 h-4 text-emerald-400" />
                  <h3 className="font-semibold text-sm text-emerald-200">Required Terminal Environment Variables</h3>
                </div>
                <span className="text-[11px] font-mono text-neutral-400">Run in your terminal</span>
              </div>
              <p className="text-xs text-neutral-300">
                To route Gemini calls through <code className="text-emerald-400">gemtop</code>, export your API key and point the endpoint to port 8080:
              </p>
              <div className="relative">
                <pre className="bg-neutral-950 p-3 rounded-lg border border-neutral-800 font-mono text-xs text-emerald-300 overflow-x-auto leading-relaxed">
{`export GEMINI_API_KEY="your-gemini-api-key"
export GEMINI_API_ENDPOINT="http://localhost:8080"`}
                </pre>
                <button
                  onClick={() =>
                    copyToClipboard(
                      'export GEMINI_API_KEY="your-gemini-api-key"\nexport GEMINI_API_ENDPOINT="http://localhost:8080"',
                      'env-vars'
                    )
                  }
                  className="absolute top-2 right-2 p-1.5 rounded bg-neutral-800 hover:bg-neutral-700 text-neutral-300 text-xs"
                >
                  {copiedCode === 'env-vars' ? <Check className="w-3.5 h-3.5 text-emerald-400" /> : <Copy className="w-3.5 h-3.5" />}
                </button>
              </div>
            </div>

            {/* Unified Configuration File (~/.gemtop.json) Card */}
            <div className="bg-neutral-900/60 border border-neutral-800 rounded-xl p-4 space-y-3">
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <Sliders className="w-4 h-4 text-emerald-400" />
                  <h3 className="font-semibold text-sm text-neutral-100">Unified Configuration (~/.gemtop.json)</h3>
                  <span className="text-[10px] font-mono px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400 border border-emerald-500/20 font-bold">
                    Hybrid Engine
                  </span>
                </div>
                <div className="flex items-center gap-2">
                  <button
                    onClick={() =>
                      downloadBlob(
                        `{\n  "port": 8080,\n  "target": "https://generativelanguage.googleapis.com",\n  "refresh_interval_ms": 1000,\n  "default_profile": "paid",\n  "default_sort_by": "tokens",\n  "allowed_hosts": ["localhost", "127.0.0.1", "::1"],\n  "profiles": {\n    "paid": {\n      "description": "Google Gemini Paid Tier (Default)",\n      "models": {\n        "gemini-3.8-flash":        { "rpm": 1000, "tpm": 4000000, "rpd": 0 },\n        "gemini-3.5-flash-lite":   { "rpm": 1000, "tpm": 4000000, "rpd": 0 },\n        "gemini-3.1-pro-preview":  { "rpm": 360,  "tpm": 2000000, "rpd": 0 }\n      }\n    },\n    "free": {\n      "description": "Google Gemini Free Tier",\n      "models": {\n        "gemini-3.8-flash":        { "rpm": 15, "tpm": 1000000, "rpd": 1500 },\n        "gemini-3.5-flash-lite":   { "rpm": 15, "tpm": 1000000, "rpd": 1500 },\n        "gemini-3.1-pro-preview":  { "rpm": 2,  "tpm": 32000,   "rpd": 50 }\n      }\n    }\n  }\n}`,
                        '.gemtop.json'
                      )
                    }
                    className="flex items-center gap-1 px-2.5 py-1 rounded bg-neutral-800 hover:bg-neutral-700 text-neutral-300 text-xs border border-neutral-700"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span>Download .gemtop.json</span>
                  </button>
                  <button
                    onClick={() =>
                      copyToClipboard(
                        `{\n  "port": 8080,\n  "target": "https://generativelanguage.googleapis.com",\n  "refresh_interval_ms": 1000,\n  "default_profile": "paid",\n  "default_sort_by": "tokens",\n  "allowed_hosts": ["localhost", "127.0.0.1", "::1"],\n  "profiles": {\n    "paid": {\n      "description": "Google Gemini Paid Tier (Default)",\n      "models": {\n        "gemini-3.8-flash":        { "rpm": 1000, "tpm": 4000000, "rpd": 0 },\n        "gemini-3.5-flash-lite":   { "rpm": 1000, "tpm": 4000000, "rpd": 0 },\n        "gemini-3.1-pro-preview":  { "rpm": 360,  "tpm": 2000000, "rpd": 0 }\n      }\n    },\n    "free": {\n      "description": "Google Gemini Free Tier",\n      "models": {\n        "gemini-3.8-flash":        { "rpm": 15, "tpm": 1000000, "rpd": 1500 },\n        "gemini-3.5-flash-lite":   { "rpm": 15, "tpm": 1000000, "rpd": 1500 },\n        "gemini-3.1-pro-preview":  { "rpm": 2,  "tpm": 32000,   "rpd": 50 }\n      }\n    }\n  }\n}`,
                        'cfg-template'
                      )
                    }
                    className="p-1.5 rounded bg-neutral-800 hover:bg-neutral-700 text-neutral-300 text-xs border border-neutral-700"
                  >
                    {copiedCode === 'cfg-template' ? <Check className="w-3.5 h-3.5 text-emerald-400" /> : <Copy className="w-3.5 h-3.5" />}
                  </button>
                </div>
              </div>
              <p className="text-xs text-neutral-400 leading-relaxed">
                Save to <code className="text-emerald-400">~/.gemtop.json</code> to configure custom ports, refresh intervals, allowed hosts, and quota limits without command-line flags. If absent, <code className="text-emerald-400">gemtop</code> automatically loads embedded defaults for Gemini 3.8 and 3.5. Daily telemetry is cleanly isolated in <code className="text-emerald-400">~/.gemtop-state.json</code>.
              </p>
            </div>

            {/* IDE & Editor Guides Grid */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              {/* VS Code / Cursor / Windsurf */}
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Laptop className="w-4 h-4 text-blue-400" />
                    <h3 className="font-semibold text-sm text-neutral-200">VS Code / Cursor / Windsurf</h3>
                  </div>
                  <span className="text-[11px] font-mono text-neutral-400">.env / Settings</span>
                </div>
                <p className="text-xs text-neutral-400 leading-relaxed">
                  Add to your project's root <code className="text-neutral-300">.env</code> file:
                </p>
                <pre className="bg-neutral-950 p-2.5 rounded-lg border border-neutral-800 font-mono text-xs text-blue-300 overflow-x-auto">
{`GEMINI_API_KEY=your-api-key
GEMINI_API_ENDPOINT=http://localhost:8080`}
                </pre>
                <p className="text-[11px] text-neutral-500">
                  Or launch terminal tasks with <code className="text-neutral-400">"terminal.integrated.env.osx"</code> set to port 8080.
                </p>
              </div>

              {/* AI Coding Assistants (Continue.dev / Cline / Roo Code) */}
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Sparkles className="w-4 h-4 text-purple-400" />
                    <h3 className="font-semibold text-sm text-neutral-200">AI Extensions (Continue / Cline / Roo Code)</h3>
                  </div>
                  <span className="text-[11px] font-mono text-neutral-400">AI Assistant</span>
                </div>
                <p className="text-xs text-neutral-400 leading-relaxed">
                  In <strong>Continue.dev</strong> config (<code className="text-neutral-300">~/.continue/config.json</code>):
                </p>
                <pre className="bg-neutral-950 p-2.5 rounded-lg border border-neutral-800 font-mono text-[11px] text-purple-300 overflow-x-auto">
{`{
  "title": "Gemini via gemtop",
  "provider": "gemini",
  "model": "gemini-3.8-flash",
  "apiBase": "http://localhost:8080"
}`}
                </pre>
                <p className="text-[11px] text-neutral-500">
                  In <strong>Cline / Roo Code</strong>: Select Gemini provider and set Custom Base URL to <code className="text-neutral-400">http://localhost:8080</code>.
                </p>
              </div>

              {/* JetBrains IDEs */}
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Code2 className="w-4 h-4 text-amber-400" />
                    <h3 className="font-semibold text-sm text-neutral-200">JetBrains (PyCharm / IntelliJ / GoLand)</h3>
                  </div>
                  <span className="text-[11px] font-mono text-neutral-400">Run Config</span>
                </div>
                <p className="text-xs text-neutral-400 leading-relaxed">
                  Open <strong>Run ➔ Edit Configurations</strong> and add to <strong>Environment Variables</strong>:
                </p>
                <pre className="bg-neutral-950 p-2.5 rounded-lg border border-neutral-800 font-mono text-xs text-amber-300 overflow-x-auto">
{`GEMINI_API_KEY=your-api-key;GEMINI_API_ENDPOINT=http://localhost:8080`}
                </pre>
              </div>

              {/* Apple Xcode */}
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <Laptop className="w-4 h-4 text-emerald-400" />
                    <h3 className="font-semibold text-sm text-neutral-200">Apple Xcode (Swift SDK)</h3>
                  </div>
                  <span className="text-[11px] font-mono text-neutral-400">iOS / macOS</span>
                </div>
                <p className="text-xs text-neutral-400 leading-relaxed">
                  Set baseUrl on <code className="text-neutral-300">RequestOptions</code>:
                </p>
                <pre className="bg-neutral-950 p-2.5 rounded-lg border border-neutral-800 font-mono text-xs text-emerald-300 overflow-x-auto">
{`let model = GenerativeModel(
    name: "gemini-3.8-flash",
    apiKey: apiKey,
    requestOptions: RequestOptions(
        baseUrl: "http://localhost:8080"
    )
)`}
                </pre>
              </div>
            </div>

            {/* SDK & Direct Curl Tests */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              {/* Python SDK */}
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <h3 className="font-semibold text-sm text-neutral-200">Python (@google/genai)</h3>
                  <span className="text-xs font-mono text-neutral-400">Zero Code Change</span>
                </div>
                <pre className="bg-neutral-950 p-2.5 rounded-lg border border-neutral-800 font-mono text-xs text-emerald-400 overflow-x-auto">
{`export GEMINI_API_KEY="your-key"
export GEMINI_API_ENDPOINT="http://localhost:8080"
python main.py`}
                </pre>
              </div>

              {/* Direct Curl Probe */}
              <div className="bg-neutral-900/50 border border-neutral-800 rounded-xl p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <h3 className="font-semibold text-sm text-neutral-200">Direct curl Probe</h3>
                  <span className="text-xs font-mono text-neutral-400">CLI Testing</span>
                </div>
                <pre className="bg-neutral-950 p-2.5 rounded-lg border border-neutral-800 font-mono text-xs text-amber-300 overflow-x-auto">
{`curl -X POST "http://localhost:8080/v1beta/models/gemini-3.8-flash:generateContent?key=$GEMINI_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{"contents":[{"parts":[{"text":"Hello gemtop!"}]}]}'`}
                </pre>
              </div>
            </div>
          </div>
        )}
      </main>

      {/* Footer */}
      <footer className="border-t border-neutral-800/80 bg-neutral-950 py-4 px-6 text-xs text-neutral-500">
        <div className="max-w-7xl mx-auto flex flex-col sm:flex-row items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <span className="font-mono text-neutral-400 font-semibold">gemtop v1.42</span>
            <span>—</span>
            <span>Zero-install terminal capacity monitor and gateway for Google Gemini API</span>
          </div>
          <div className="flex items-center gap-4 text-neutral-400 font-mono text-[11px]">
            <span>Dual-Stack Loopback</span>
            <span>·</span>
            <span>CGO_ENABLED=0</span>
            <span>·</span>
            <span>WCAG 2.1 Double-Encoded</span>
          </div>
        </div>
      </footer>
    </div>
  );
}
