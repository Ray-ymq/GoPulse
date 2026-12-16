import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// 后端地址可通过 GOPULSE_BACKEND 覆盖，默认指向本地启动的服务。
const backendTarget = process.env.GOPULSE_BACKEND ?? 'http://127.0.0.1:8080'

// https://vite.dev/config/
export default defineConfig({
  plugins: [react()],
  server: {
    // 5173 在部分 Windows/WSL 环境会落在系统保留端口段内，这里固定用 3000。
    port: 3000,
    strictPort: true,
    proxy: {
      '/api': { target: backendTarget, changeOrigin: true },
      '/healthz': { target: backendTarget, changeOrigin: true },
      '/readyz': { target: backendTarget, changeOrigin: true },
    },
  },
})
