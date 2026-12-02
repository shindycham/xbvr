<template>
  <div class="container">
    <b-loading :is-full-page="false" :active.sync="isLoading" />
    <div class="content">
      <h3>{{ $t('VRPorn Downloader') }}</h3>
      <hr />

      <p>
        {{ $t('Download full-length videos from vrporn.com for scenes already in your library.') }}
        {{ $t('VRPorn scenes show a download button in the scene list.') }}
      </p>

      <b-field>
        <b-switch v-model="settings.enabled" type="is-info">
          {{ $t('Enable VRPorn downloads') }}
        </b-switch>
      </b-field>

      <b-field :label="$t('Download folder')"
        :message="$t('Folder on this machine to save downloads. Put it inside a scanned library volume so xbvr links the finished file automatically.')">
        <b-input v-model="settings.downloadDir" placeholder="/path/to/library/VRPorn" expanded></b-input>
      </b-field>

      <b-field :label="$t('Cookie config key')"
        :message="$t('The collector config (Options -> Advanced) that holds your vrporn.com cookies, including atoken and rtoken.')">
        <b-input v-model="settings.cookieConfigKey" placeholder="vrporn.com-downloader" expanded></b-input>
      </b-field>

      <b-field :message="$t('Cookies are read from the collector config first; the Firefox profile is only used when that is empty.')">
        <b-switch v-model="settings.useFirefoxCookies" type="is-dark">
          {{ $t('Fall back to a local Firefox profile when no cookies are configured') }}
        </b-switch>
      </b-field>

      <hr />

      <h4 class="title is-6">{{ $t('Session') }}</h4>

      <b-field>
        <b-tag :type="tokenTagType">{{ tokenStatusText }}</b-tag>
      </b-field>

      <p class="is-size-7 has-text-grey">
        {{ $t('vrporn.com uses a short-lived access token (atoken) and a refresh token (rtoken). With automatic refresh on, xbvr renews the access token itself. The site rotates the refresh token on every refresh, so the browser and xbvr should not share one session: log in from a private window for xbvr, or paste the rtoken from that separate session below.') }}
      </p>

      <b-field>
        <b-switch v-model="settings.autoRefreshToken" type="is-info">
          {{ $t('Keep the session alive automatically') }}
        </b-switch>
      </b-field>

      <b-field :label="$t('Refresh token (rtoken)')"
        :message="$t('Paste the rtoken cookie from vrporn.com. Tip: log in from a private/incognito window and copy that rtoken, so xbvr gets its own session instead of rotating your main browser one.')">
        <b-input v-model="settings.refreshToken" password-reveal type="password" placeholder="rtoken" expanded></b-input>
      </b-field>

      <p class="is-size-7 has-text-grey" v-if="settings.autoRefreshToken && !settings.refreshToken">
        {{ $t('No refresh token set: xbvr will try to use the one from your configured cookies / Firefox profile. If both share it, whichever refreshes first logs the other out - use a separate login to avoid that.') }}
      </p>

      <b-field>
        <b-switch v-model="settings.rescanAfterDownload" type="is-dark">
          {{ $t('Rescan volumes after a download to link the file') }}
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
        {{ $t('Full videos require an active VRPorn.com subscription. Without one the site only offers the free trailer, and xbvr reports that instead of downloading a preview.') }}
      </b-message>

      <b-field>
        <router-link to="./downloads">{{ $t('View all downloads') }} &rarr;</router-link>
      </b-field>

      <b-button type="is-primary" :loading="saving" @click="save">{{ $t('Save') }}</b-button>
    </div>
  </div>
</template>

<script>
import ky from 'ky'

export default {
  name: 'VRPornDownloader',
  data () {
    return {
      isLoading: true,
      saving: false,
      cookieSource: 'none',
      tokenValid: false,
      tokenExpires: '',
      settings: {
        enabled: true,
        downloadDir: '',
        cookieConfigKey: 'vrporn.com-downloader',
        useFirefoxCookies: true,
        autoRefreshToken: false,
        refreshToken: '',
        concurrentDownloads: 1,
        rescanAfterDownload: true
      }
    }
  },
  computed: {
    cookieTagType () {
      switch (this.cookieSource) {
        case 'config': return 'is-success'
        case 'token': return 'is-success'
        case 'firefox': return 'is-info'
        default: return 'is-danger'
      }
    },
    cookieStatusText () {
      switch (this.cookieSource) {
        case 'config': return this.$t('Cookies found in the collector config')
        case 'token': return this.$t('Using automatic session refresh (refresh token)')
        case 'firefox': return this.$t('No configured cookies; a local Firefox profile will be used')
        default: return this.$t('No vrporn.com session found - downloads will fail')
      }
    },
    tokenTagType () {
      if (this.tokenValid) { return 'is-success' }
      if (this.settings.autoRefreshToken) { return 'is-warning' }
      return 'is-danger'
    },
    tokenStatusText () {
      if (this.tokenValid) {
        if (this.tokenExpires) {
          return this.$t('Session valid until') + ' ' + new Date(this.tokenExpires).toLocaleString()
        }
        return this.$t('Session valid')
      }
      if (this.settings.autoRefreshToken) {
        return this.$t('Session expired - it will refresh automatically on the next use')
      }
      return this.$t('Session expired - open vrporn.com in a browser, or enable automatic refresh')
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
        if (state.config && state.config.vrpornDownloader) {
          this.settings = { ...this.settings, ...state.config.vrpornDownloader }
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
        this.cookieSource = status.vrporn_cookie_source
        this.tokenValid = !!status.vrporn_token_valid
        this.tokenExpires = status.vrporn_token_expires || ''
      } catch (e) {
        this.cookieSource = 'none'
      }
    },
    async save () {
      this.saving = true
      try {
        const saved = await ky.put('/api/options/vrporn-downloader', { json: this.settings }).json()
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
