const BASE = import.meta.env.VITE_API_BASE ?? ''

/**
 * Generate a polyglot file.
 * @param {Object} files - { image, media, html, pdf, zip, tar, bin, deb, exe, iso } — File objects or null
 * @param {string} outputName - desired output filename
 * @returns {{ blob: Blob, filename: string, formats: string[], size: number }}
 */
export async function generatePolyglot(files, outputName) {
  const form = new FormData()
  form.append('output_name', outputName)

  for (const [field, file] of Object.entries(files)) {
    if (file) form.append(field, file)
  }

  const res = await fetch(`${BASE}/api/generate`, {
    method: 'POST',
    body: form,
  })

  if (!res.ok) {
    let msg = `Server error ${res.status}`
    try {
      const json = await res.json()
      if (json.error) msg = json.error
    } catch {}
    throw new Error(msg)
  }

  const blob = await res.blob()
  const formatsHeader = res.headers.get('X-Detected-Formats') ?? ''
  const formats = formatsHeader ? formatsHeader.split(',').filter(Boolean) : []

  const disposition = res.headers.get('Content-Disposition') ?? ''
  const match = disposition.match(/filename="([^"]+)"/)
  const filename = match ? match[1] : outputName

  return { blob, filename, formats, size: blob.size }
}

/**
 * Inspect a file and detect its formats.
 * @param {File} file
 * @returns {{ filename: string, size: number, formats: Array<{name,valid,detail}> }}
 */
export async function inspectFile(file) {
  const form = new FormData()
  form.append('file', file)

  const res = await fetch(`${BASE}/api/inspect`, {
    method: 'POST',
    body: form,
  })

  if (!res.ok) {
    let msg = `Server error ${res.status}`
    try {
      const json = await res.json()
      if (json.error) msg = json.error
    } catch {}
    throw new Error(msg)
  }

  return res.json()
}

/**
 * Trigger a browser download for a Blob.
 */
export function downloadBlob(blob, filename) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  setTimeout(() => URL.revokeObjectURL(url), 10000)
}

export function formatBytes(bytes) {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}
