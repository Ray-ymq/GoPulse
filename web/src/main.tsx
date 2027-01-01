import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from 'react-router-dom'
import { QueryClientProvider } from '@tanstack/react-query'
import { router } from './router'
import { queryClient } from './app/queryClient'
import { AuthProvider } from './auth/AuthProvider'
import { Feedback } from './app/Feedback'
import './styles.css'
import './styles/community.css'
createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <AuthProvider>
        <Feedback>
          <RouterProvider router={router} />
        </Feedback>
      </AuthProvider>
    </QueryClientProvider>
  </StrictMode>,
)
