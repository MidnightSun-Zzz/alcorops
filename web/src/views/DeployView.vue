<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { useClusterStore } from '@/stores/cluster'
import AppShell from '@/components/AppShell.vue'
import DeployWizard from '@/components/DeployWizard.vue'

const cluster = useClusterStore()

onMounted(() => {
  cluster.startStream()
  if (!cluster.overview) {
    void cluster.refreshNow(false)
  }
})

onBeforeUnmount(() => {
  cluster.stopStream()
})
</script>

<template>
  <AppShell crumb-section="部署新模型" :show-sync="true">
    <DeployWizard />
  </AppShell>
</template>
