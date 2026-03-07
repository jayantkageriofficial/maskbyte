import { useState, useRef } from 'react'
import CategoryCard from './components/CategoryCard.jsx'
import FormatBadge from './components/FormatBadge.jsx'
import { CATEGORIES, OUTPUT_EXTENSIONS } from './lib/categories.js'
import { generatePolyglot, inspectFile, downloadBlob, formatBytes } from './lib/api.js'

// ─── Tab: Generate ─────────────────────────────────────────────────────────────

function GeneratePage() {
  const initialFiles = Object.fromEntries(CATEGORIES.map((c) => [c.id, null]))
  const [files, setFiles] = useState(initialFiles)
  const [outputBase, setOutputBase] = useState('output')
  const [outputExt, setOutputExt] = useState('.mp4')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState(null)
  const [result, setResult] = useState(null)

  const setFile = (id) => (file) =>
    setFiles((prev) => ({ ...prev, [id]: file }))

  const hasAnyFile = Object.values(files).some(Boolean)
  const outputName = outputBase.trim() || 'output'

  const handleGenerate = async () => {
    setLoading(true)
    setError(null)
    setResult(null)
    try {
      const fileMap = Object.fromEntries(
        CATEGORIES.map((c) => [c.field, files[c.id]])
      )
      const res = await generatePolyglot(fileMap, outputName + outputExt)
      setResult(res)
    } catch (err) {
      setError(err.message)
    } finally {
      setLoading(false)
    }
  }

  const handleDownload = () => {
    if (result) downloadBlob(result.blob, result.filename)
  }

  return (
    <div className="space-y-8">
      {/* Input files grid */}
      <section>
        <div className="flex items-center gap-3 mb-4">
          <div className="h-px flex-1 bg-[#252540]" />
          <span className="text-xs text-slate-500 font-mono uppercase tracking-widest">Input Files</span>
          <div className="h-px flex-1 bg-[#252540]" />
        </div>
        <p className="text-xs text-slate-600 mb-4 text-center">
          Select one file per category. All fields are optional — the engine always produces an ICO + MP4 base.
        </p>
        <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 gap-3">
          {CATEGORIES.map((cat) => (
            <CategoryCard
              key={cat.id}
              category={cat}
              file={files[cat.id]}
              onChange={setFile(cat.id)}
            />
          ))}
        </div>
      </section>

      {/* Output config */}
      <section className="card p-5">
        <div className="flex items-center gap-3 mb-4">
          <div className="h-px flex-1 bg-[#252540]" />
          <span className="text-xs text-slate-500 font-mono uppercase tracking-widest">Output</span>
          <div className="h-px flex-1 bg-[#252540]" />
        </div>

        <div className="flex flex-col sm:flex-row gap-3 items-end">
          <div className="flex-1">
            <label className="block text-xs text-slate-500 mb-1.5">Filename</label>
            <input
              className="input w-full"
              value={outputBase}
              onChange={(e) => setOutputBase(e.target.value)}
              placeholder="output"
              spellCheck={false}
            />
          </div>

          <div>
            <label className="block text-xs text-slate-500 mb-1.5">Extension</label>
            <div className="flex gap-1.5 flex-wrap">
              {OUTPUT_EXTENSIONS.map(({ ext, label }) => (
                <button
                  key={ext}
                  onClick={() => setOutputExt(ext)}
                  className={`
                    px-3 py-2 rounded-lg text-xs font-mono border transition-all
                    ${outputExt === ext
                      ? 'bg-violet-700 border-violet-600 text-white'
                      : 'bg-[#1a1a2a] border-[#252540] text-slate-400 hover:border-[#3d3d60]'}
                  `}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
        </div>

        <div className="mt-4 flex items-center gap-3">
          <div className="h-px flex-1 bg-[#252540]" />
          <span className="text-xs text-slate-600 font-mono">{outputName}{outputExt}</span>
          <div className="h-px flex-1 bg-[#252540]" />
        </div>
      </section>

      {/* Generate button */}
      <div className="flex justify-center">
        <button
          className="btn-primary min-w-[200px] text-sm relative"
          onClick={handleGenerate}
          disabled={loading}
        >
          {loading ? (
            <span className="flex items-center gap-2 justify-center">
              <SpinnerIcon />
              Generating…
            </span>
          ) : (
            <span className="flex items-center gap-2 justify-center">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" className="w-4 h-4">
                <polygon points="5 3 19 12 5 21 5 3" />
              </svg>
              Generate Polyglot
            </span>
          )}
        </button>
      </div>

      {/* Error */}
      {error && (
        <div className="card border-red-500/30 bg-red-500/5 p-4">
          <div className="flex items-start gap-3">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" className="w-5 h-5 text-red-400 shrink-0 mt-0.5">
              <circle cx="12" cy="12" r="10" />
              <line x1="12" y1="8" x2="12" y2="12" />
              <line x1="12" y1="16" x2="12.01" y2="16" />
            </svg>
            <div>
              <p className="text-sm text-red-400 font-medium">Generation failed</p>
              <p className="text-xs text-red-500/80 mt-1 font-mono break-all">{error}</p>
            </div>
          </div>
        </div>
      )}

      {/* Result */}
      {result && (
        <div className="card border-emerald-500/30 bg-emerald-500/5 p-5 space-y-4">
          <div className="flex items-center gap-2">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="w-5 h-5 text-emerald-400">
              <path d="M20 6 9 17l-5-5" />
            </svg>
            <span className="text-sm text-emerald-400 font-medium">Polyglot generated successfully</span>
            <span className="ml-auto text-xs text-slate-500 font-mono">{formatBytes(result.size)}</span>
          </div>

          {result.formats.length > 0 && (
            <div>
              <p className="text-xs text-slate-500 mb-2">Detected formats</p>
              <div className="flex flex-wrap gap-2">
                {result.formats.map((f) => (
                  <FormatBadge key={f} name={f} valid />
                ))}
              </div>
            </div>
          )}

          <button
            onClick={handleDownload}
            className="btn-primary w-full flex items-center justify-center gap-2 text-sm"
          >
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" className="w-4 h-4">
              <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
              <path d="m7 10 5 5 5-5" />
              <line x1="12" y1="15" x2="12" y2="3" />
            </svg>
            Download {result.filename}
          </button>
        </div>
      )}
    </div>
  )
}

// ─── Tab: Inspect ───────────────────────────────────────────────────────────────

function InspectPage() {
  const [file, setFile] = useState(null)
  const [dragging, setDragging] = useState(false)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState(null)
  const [result, setResult] = useState(null)
  const inputRef = useRef(null)

  const handleFile = async (f) => {
    setFile(f)
    setError(null)
    setResult(null)
    setLoading(true)
    try {
      const data = await inspectFile(f)
      setResult(data)
    } catch (err) {
      setError(err.message)
    } finally {
      setLoading(false)
    }
  }

  const handleDrop = (e) => {
    e.preventDefault()
    setDragging(false)
    const f = e.dataTransfer.files[0]
    if (f) handleFile(f)
  }

  const detected = result?.formats?.filter((f) => f.valid) ?? []
  const missing = result?.formats?.filter((f) => !f.valid) ?? []

  return (
    <div className="space-y-6 max-w-2xl mx-auto">
      {/* Drop zone */}
      <div
        className={`
          card p-8 flex flex-col items-center justify-center gap-4 cursor-pointer
          transition-all duration-200 border-dashed
          ${dragging ? 'border-violet-500 bg-violet-500/5' : 'hover:border-[#3d3d60]'}
        `}
        onClick={() => inputRef.current?.click()}
        onDrop={handleDrop}
        onDragOver={(e) => { e.preventDefault(); setDragging(true) }}
        onDragLeave={() => setDragging(false)}
      >
        <input
          ref={inputRef}
          type="file"
          className="hidden"
          onChange={(e) => { const f = e.target.files?.[0]; if (f) handleFile(f) }}
        />
        {loading ? (
          <SpinnerIcon className="w-8 h-8 text-violet-400" />
        ) : (
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" className="w-10 h-10 text-slate-600">
            <path d="M9 3H5a2 2 0 0 0-2 2v4m6-6h10a2 2 0 0 1 2 2v4M9 3v18m0 0h10a2 2 0 0 0 2-2V9M9 21H5a2 2 0 0 1-2-2V9m0 0h18" />
          </svg>
        )}
        <div className="text-center">
          <p className="text-sm text-slate-400">
            {loading ? 'Scanning…' : file ? file.name : 'Drop any file here to inspect'}
          </p>
          {!loading && (
            <p className="text-xs text-slate-600 mt-1">
              Detects ICO, MP4, PNG, HTML, PDF, ZIP, TAR, EXE, ELF, DEB and more
            </p>
          )}
        </div>
      </div>

      {/* Error */}
      {error && (
        <div className="card border-red-500/30 bg-red-500/5 p-4 text-sm text-red-400">
          {error}
        </div>
      )}

      {/* Results */}
      {result && (
        <div className="card p-5 space-y-5">
          <div className="flex items-center justify-between text-xs text-slate-500 font-mono">
            <span className="truncate">{result.filename}</span>
            <span className="shrink-0 ml-3">{formatBytes(result.size)}</span>
          </div>

          {detected.length > 0 && (
            <div>
              <p className="text-xs text-slate-500 mb-3 uppercase tracking-widest">Detected ({detected.length})</p>
              <div className="grid gap-2">
                {detected.map((f) => (
                  <div key={f.name} className="flex items-center gap-3 px-3 py-2 bg-[#0d0d14] rounded-lg border border-[#252540]">
                    <FormatBadge name={f.name} valid detail={f.detail} />
                    <span className="text-xs text-slate-500 font-mono truncate">{f.detail}</span>
                  </div>
                ))}
              </div>
            </div>
          )}

          {missing.length > 0 && (
            <details className="group">
              <summary className="cursor-pointer text-xs text-slate-600 uppercase tracking-widest flex items-center gap-2 list-none">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="w-3 h-3 transition-transform group-open:rotate-90">
                  <path d="m9 18 6-6-6-6" />
                </svg>
                Not present ({missing.length})
              </summary>
              <div className="mt-3 flex flex-wrap gap-2">
                {missing.map((f) => (
                  <FormatBadge key={f.name} name={f.name} valid={false} detail={f.detail} />
                ))}
              </div>
            </details>
          )}
        </div>
      )}
    </div>
  )
}

// ─── Spinner ────────────────────────────────────────────────────────────────────

function SpinnerIcon({ className = 'w-4 h-4' }) {
  return (
    <svg className={`animate-spin ${className}`} viewBox="0 0 24 24" fill="none">
      <circle className="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="4" />
      <path className="opacity-75" fill="currentColor" d="M4 12a8 8 0 0 1 8-8V0C5.373 0 0 5.373 0 12h4z" />
    </svg>
  )
}

// ─── Root App ──────────────────────────────────────────────────────────────────

export default function App() {
  const [tab, setTab] = useState('generate')

  return (
    <div className="min-h-screen flex flex-col">
      {/* Header */}
      <header className="border-b border-[#252540] bg-[#0d0d14]/80 backdrop-blur sticky top-0 z-20">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 h-14 flex items-center justify-between">
          <div className="flex items-center gap-3">
            <div className="w-8 h-8 rounded-lg bg-violet-700/30 border border-violet-600/40 flex items-center justify-center">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" className="w-4 h-4 text-violet-400">
                <path d="M12 2L2 7l10 5 10-5-10-5z" />
                <path d="m2 17 10 5 10-5" />
                <path d="m2 12 10 5 10-5" />
              </svg>
            </div>
            <div>
              <h1 className="text-sm font-bold text-slate-100 tracking-tight">MaskByte</h1>
              <p className="text-[10px] text-slate-600 leading-none">Polyglot File Generator</p>
            </div>
          </div>

          {/* Tabs */}
          <nav className="flex items-center gap-1 bg-[#1a1a2a] rounded-lg p-1 border border-[#252540]">
            {[
              { id: 'generate', label: 'Generate' },
              { id: 'inspect', label: 'Inspect' },
            ].map(({ id, label }) => (
              <button
                key={id}
                onClick={() => setTab(id)}
                className={`
                  px-4 py-1.5 rounded-md text-xs font-medium transition-all
                  ${tab === id
                    ? 'bg-violet-700 text-white shadow'
                    : 'text-slate-500 hover:text-slate-300'}
                `}
              >
                {label}
              </button>
            ))}
          </nav>

          {/* Right: links */}
          <div className="flex items-center gap-2 text-xs text-slate-600">
            <span className="hidden sm:inline">Security Research Tool</span>
          </div>
        </div>
      </header>

      {/* Body */}
      <main className="flex-1 max-w-7xl mx-auto w-full px-4 sm:px-6 py-8">
        {tab === 'generate' ? <GeneratePage /> : <InspectPage />}
      </main>

      {/* Footer */}
      <footer className="border-t border-[#252540] px-6 py-4 text-center">
        <p className="text-[10px] text-slate-700 font-mono">
          MaskByte — for authorized security testing, CTF challenges, digital watermarking &amp; IP protection research
        </p>
      </footer>
    </div>
  )
}
