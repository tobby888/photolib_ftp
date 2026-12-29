import { svelte } from '@sveltejs/vite-plugin-svelte'
import { defineConfig } from 'vite'

const backend = 'http://127.0.0.1:8093'

export default defineConfig({
  plugins: [svelte()],
  server: { proxy: { '/api': backend, '/auth': backend } },
})
