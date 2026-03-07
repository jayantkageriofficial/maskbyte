/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{js,jsx}'],
  theme: {
    extend: {
      colors: {
        surface: {
          DEFAULT: '#0d0d14',
          card: '#13131e',
          raised: '#1a1a2a',
          border: '#252540',
        },
        accent: {
          DEFAULT: '#7c3aed',
          dim: '#4c1d95',
          glow: '#a78bfa',
        },
        success: '#10b981',
        danger: '#ef4444',
        warn: '#f59e0b',
      },
      fontFamily: {
        mono: ['JetBrains Mono', 'Fira Code', 'Cascadia Code', 'ui-monospace', 'monospace'],
      },
    },
  },
  plugins: [],
}
