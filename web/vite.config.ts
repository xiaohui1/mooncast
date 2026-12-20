import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

import { readFileSync } from 'node:fs'

// Bundle only this build and the preceding stable notes, never the entire history.
const history = readFileSync(new URL('../CHANGELOG.md', import.meta.url), 'utf8').replace(/\r\n/g, '\n')
const sections = history.split(/(?=^## v\d+\.\d+\.\d+[^\n]*$)/m).slice(1,3).map(text => ({
  version: text.split('\n')[0].slice(4).trim(), notes: text.trim()
}))

export default defineConfig({
  define: { __BUNDLED_RELEASES__: JSON.stringify(sections) },
  plugins: [react(), tailwindcss()],
  build: {
    outDir: '../internal/server/dist',
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:5220',
    },
  },
})
