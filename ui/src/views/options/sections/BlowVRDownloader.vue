<template>
  <div class="container">
    <b-loading :is-full-page="false" :active.sync="isLoading" />
    <div class="content">
      <h3>{{ $t('BlowVR Downloader') }}</h3>
      <hr />

      <p>
        {{ $t('Download full-length videos from blowvr.com for scenes already in your library.') }}
        {{ $t('Scenes scraped from BlowVR show a download button in the scene list.') }}
        {{ $t('Trial accounts cannot use the site\'s download button. The downloader reads the signed URLs from the scene page instead; if that ever fails, paste a URL from the developer console into the download dialog.') }}
      </p>

      <b-field>
        <b-switch v-model="settings.enabled" type="is-info">
          {{ $t('Enable BlowVR downloads') }}
        </b-switch>
      </b-field>

      <b-field :label="$t('Download folder')"
        :message="$t('Folder on this machine to save downloads. Put it inside a scanned library volume so xbvr links the finished file automatically.')">
        <b-input v-model="settings.downloadDir" placeholder="/path/to/library/BlowVR" expanded></b-input>
      </b-field>

      <b-field :label="$t('Cookie config key')"
        :message="$t('The collector config (Options -> Advanced) that holds your blowvr.com cookies. Any logged-in session cookie works.')">
        <b-input v-model="settings.cookieConfigKey" placeholder="blowvr.com-downloader" expanded></b-input>
      </b-field>

      <b-field :message="$t('Cookies are read from the collector config first; the Firefox profile is only used when that is empty.')">
        <b-switch v-model="settings.useFirefoxCookies" type="is-dark">
          {{ $t('Fall back to a local Firefox profile when no cookies are configured') }}
        </b-switch>
      </b-field>

      <b-field>
        <b-switch v-model="settings.rescanAfterDownload" type="is-dark">
          {{ $t('Rescan volumes after a download to link the file') }}
        </b-switch>
      </b-field>

      <b-field :message="$t('BlowVR offers a toy script (funscript) for many scenes. Save it next to the video so players can use it.')">
        <b-switch v-model="settings.downloadToyScripts" type="is-dark">
          {{ $t('Also download the toy script when available') }}
        </b-switch>
      </b-field>

      <b-field :label="$t('Simultaneous downloads')"
        :message="$t('How many downloads run at once. Additional downloads wait in the queue shown on the Downloads page.')">
        <b-input v-model.number="settings.concurrentDownloads" type="number" min="1" max="10" expanded></b-input>
      </b-field>

      <b-field>
        <b-tag :type="cookieTagType">{{ cookieStatusText }}</b-tag>
      </b-field>

      <b-message type="is-info" :closable="false">
        {{ $t('BlowVR limits downloads per day. The site enforces the limit; a refused download shows its reason in the download dialog.') }}
      </b-message>

      <b-field>
        <router-link to="./downloads">{{ $t('View all downloads and remaining quota') }} &rarr;</router-link>
      </b-field>

      <b-button type="is-primary" :loading="saving" @click="save">{{ $t('Save') }}</b-button>
    </div>
  </div>
</template>

<script>
import ky from 'ky'

export default {
  name: 'BlowVRDownloader',
  data () {
    return {
      isLoading: true,
      saving: false,
      cookieSource: 'none',
      settings: {
        enabled: true,
        downloadDir: '',
        cookieConfigKey: 'blowvr.com-downloader',
        useFirefoxCookies: true,
        concurrentDownloads: 1,
        rescanAfterDownload: true,
        downloadToyScripts: true
      }
    }
  },
  computed: {
    cookieTagType () {
      switch (this.cookieSource) {
        case 'config': return 'is-success'
        case 'firefox': return 'is-info'
        default: return 'is-danger'
      }
    },
    cookieStatusText () {
      switch (this.cookieSource) {
        case 'config': return this.$t('Cookies found in the collector config')
        case 'firefox': return this.$t('No configured cookies; a local Firefox profile will be used')
        default: return this.$t('No blowvr.com cookies found - downloads will fail')
      }
    }
  },
  mounted () {
    this.load()
  },
  methods: {
    async load () {
      this.isLoading = true
      try {
        const state = await ky.get('/api/options/state').json()
        if (state.config && state.config.blowvrDownloader) {
          this.settings = { ...this.settings, ...state.config.blowvrDownloader }
        }
        await this.refreshStatus()
      } catch (e) {
        this.$buefy.toast.open({ message: e.message, type: 'is-danger' })
      } finally {
        this.isLoading = false
      }
    },
    async refreshStatus () {
      try {
        const status = await ky.get('/api/download/status').json()
        this.cookieSource = status.blowvr_cookie_source
      } catch (e) {
        this.cookieSource = 'none'
      }
    },
    async save () {
      this.saving = true
      try {
        const saved = await ky.put('/api/options/blowvr-downloader', { json: this.settings }).json()
        this.settings = { ...this.settings, ...saved }
        await this.refreshStatus()
        this.$buefy.toast.open({ message: this.$t('Saved'), type: 'is-success' })
      } catch (e) {
        this.$buefy.toast.open({ message: e.message, type: 'is-danger' })
      } finally {
        this.saving = false
      }
    }
  }
}
</script>
