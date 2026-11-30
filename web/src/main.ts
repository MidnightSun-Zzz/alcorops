import '@fontsource/ibm-plex-mono/400.css'
import '@fontsource/ibm-plex-mono/500.css'
import '@fontsource/ibm-plex-mono/600.css'
import './styles/main.css'

import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import router from './router'
import { setUnauthorizedHandler } from './api/client'
import { useAuthStore } from './stores/auth'
import { useClusterStore } from './stores/cluster'
import { useThemeStore } from './stores/theme'

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)
app.use(router)
useThemeStore(pinia)

setUnauthorizedHandler(() => {
  const auth = useAuthStore(pinia)
  const cluster = useClusterStore(pinia)
  cluster.stopStream(true)
  auth.clearSession()
  if (router.currentRoute.value.name !== 'login') {
    const redirect = router.currentRoute.value.fullPath
    void router.push({
      path: '/login',
      query: redirect && redirect !== '/' ? { redirect } : undefined,
    })
  }
})

app.mount('#app')
