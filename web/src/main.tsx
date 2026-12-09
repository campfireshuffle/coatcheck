import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClientProvider } from '@tanstack/react-query'

import App from '@/App'
import { Toaster } from '@/components/ui/sonner'
import { TooltipProvider } from '@/components/ui/tooltip'
import { queryClient } from '@/store'
import './index.css'

// A system theme switch applies at once: transitions stay off until the new colours are drawn,
// whether the browser restyles before or after this event.
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
  const root = document.documentElement
  root.classList.add('theme-switch')
  requestAnimationFrame(() => setTimeout(() => root.classList.remove('theme-switch')))
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <App />
        <Toaster />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
)
