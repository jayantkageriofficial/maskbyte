const COLOR_MAP = {
  ICO: "bg-sky-500/15 text-sky-400 border-sky-500/30",
  MP4: "bg-violet-500/15 text-violet-400 border-violet-500/30",
  PNG: "bg-emerald-500/15 text-emerald-400 border-emerald-500/30",
  HTML: "bg-orange-500/15 text-orange-400 border-orange-500/30",
  PDF: "bg-red-500/15 text-red-400 border-red-500/30",
  ZIP: "bg-yellow-500/15 text-yellow-400 border-yellow-500/30",
  TAR: "bg-lime-500/15 text-lime-400 border-lime-500/30",
  ELF: "bg-indigo-500/15 text-indigo-400 border-indigo-500/30",
  JPEG: "bg-amber-500/15 text-amber-400 border-amber-500/30",
  GIF: "bg-fuchsia-500/15 text-fuchsia-400 border-fuchsia-500/30",
  BMP: "bg-rose-500/15 text-rose-400 border-rose-500/30",
  TIFF: "bg-purple-500/15 text-purple-400 border-purple-500/30",
  WebM: "bg-teal-500/15 text-teal-400 border-teal-500/30",
  MP3: "bg-violet-500/15 text-violet-400 border-violet-500/30",
  WAV: "bg-sky-500/15 text-sky-400 border-sky-500/30",
  FLAC: "bg-emerald-500/15 text-emerald-400 border-emerald-500/30",
  OGG: "bg-lime-500/15 text-lime-400 border-lime-500/30",
  RAR: "bg-orange-500/15 text-orange-400 border-orange-500/30",
  "7Z": "bg-red-500/15 text-red-400 border-red-500/30",
  GZIP: "bg-yellow-500/15 text-yellow-400 border-yellow-500/30",
};

export default function FormatBadge({ name, valid = true, detail }) {
  const colors = valid
    ? (COLOR_MAP[name] ?? "bg-slate-500/15 text-slate-400 border-slate-500/30")
    : "bg-slate-800/30 text-slate-600 border-slate-700/30";

  return (
    <span
      className={`inline-flex items-center gap-1 px-2 py-1 rounded border text-xs font-mono ${colors}`}
      title={detail}
    >
      {valid && (
        <svg
          viewBox="0 0 12 12"
          fill="currentColor"
          className="w-2.5 h-2.5 shrink-0"
        >
          <path d="M10.28 2.28 4 8.56 1.72 6.28A1 1 0 0 0 .28 7.72l3 3a1 1 0 0 0 1.44 0l7-7a1 1 0 0 0-1.44-1.44z" />
        </svg>
      )}
      {name}
    </span>
  );
}
