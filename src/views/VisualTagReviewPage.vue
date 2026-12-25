<template>
	<div class="visual-review-page">
		<div class="container-fluid py-4">
			<!-- Header -->
			<div class="page-header mb-4">
				<div>
					<h1>
						<font-awesome-icon :icon="['fas', 'eye']" class="me-3" />
						Visual Tag Review
					</h1>
					<p class="text-muted mb-0">
						Frame-scan suggestions from the vision model. Nothing is applied until you approve it.
					</p>
				</div>
				<div class="header-actions">
					<button class="btn btn-outline-secondary me-2" @click="loadStats" :disabled="loadingStats">
						<font-awesome-icon :icon="['fas', 'rotate']" :spin="loadingStats" class="me-2" />
						Refresh
					</button>
					<button class="btn btn-primary" @click="showScanModal = true">
						<font-awesome-icon :icon="['fas', 'magnifying-glass']" class="me-2" />
						Scan Videos
					</button>
				</div>
			</div>

			<!-- Stats -->
			<div class="stats-row mb-4">
				<div class="stat-card">
					<div class="stat-value">{{ stats.videos_analyzed || 0 }}</div>
					<div class="stat-label">Videos Scanned</div>
				</div>
				<div class="stat-card">
					<div class="stat-value">{{ stats.videos_remaining || 0 }}</div>
					<div class="stat-label">Not Yet Scanned</div>
				</div>
				<div class="stat-card highlight">
					<div class="stat-value">{{ stats.pending || 0 }}</div>
					<div class="stat-label">Pending Review</div>
				</div>
				<div class="stat-card">
					<div class="stat-value">{{ stats.approved || 0 }}</div>
					<div class="stat-label">Approved</div>
				</div>
				<div class="stat-card">
					<div class="stat-value">{{ stats.rejected || 0 }}</div>
					<div class="stat-label">Rejected</div>
				</div>
				<div class="stat-card">
					<div class="stat-value">${{ (stats.total_cost_usd || 0).toFixed(4) }}</div>
					<div class="stat-label">Total Spend</div>
				</div>
			</div>

			<!-- Filters + bulk actions -->
			<div class="toolbar mb-3">
				<div class="d-flex align-items-center gap-3 flex-wrap">
					<div class="filter-group">
						<label class="form-label mb-0 me-2">Min confidence</label>
						<select v-model.number="minConfidence" class="form-select form-select-sm" @change="reload">
							<option :value="0">Any</option>
							<option :value="0.6">60%+</option>
							<option :value="0.7">70%+</option>
							<option :value="0.8">80%+</option>
							<option :value="0.9">90%+</option>
						</select>
					</div>
					<div class="filter-group">
						<label class="form-label mb-0 me-2">Tag</label>
						<select v-model="tagFilter" class="form-select form-select-sm">
							<option value="">All tags</option>
							<option v-for="t in availableTags" :key="t" :value="t">{{ t }}</option>
						</select>
					</div>
					<div class="ms-auto d-flex gap-2">
						<button
							class="btn btn-sm btn-success"
							:disabled="!selectedIds.length || reviewing"
							@click="review(true)"
						>
							<font-awesome-icon :icon="['fas', 'check']" class="me-1" />
							Approve ({{ selectedIds.length }})
						</button>
						<button
							class="btn btn-sm btn-outline-danger"
							:disabled="!selectedIds.length || reviewing"
							@click="review(false)"
						>
							<font-awesome-icon :icon="['fas', 'xmark']" class="me-1" />
							Reject ({{ selectedIds.length }})
						</button>
					</div>
				</div>
			</div>

			<!-- Per-tag bulk review — the only workable shape at 20k videos -->
			<div v-if="tagSummaries.length" class="tag-summary-panel mb-4">
				<div class="panel-header">
					<h5 class="mb-0">
						<font-awesome-icon :icon="['fas', 'layer-group']" class="me-2" />
						Review by Tag
					</h5>
					<span class="text-muted small">Approve or reject every pending suggestion for a tag at once</span>
				</div>
				<div class="tag-summary-list">
					<div v-for="t in tagSummaries" :key="t.tag_name + '|' + t.content_type" class="tag-summary-row">
						<div class="ts-thumb">
							<img
								v-if="t.sample_thumbnail"
								:src="getAssetURL(t.sample_thumbnail)"
								:alt="t.tag_name"
								loading="lazy"
								@error="$event.target.style.display = 'none'"
							/>
							<font-awesome-icon v-else :icon="['fas', 'film']" />
						</div>
						<div class="ts-info">
							<div class="ts-name">
								{{ t.tag_name }}
								<span class="content-type-badge" :class="'ct-' + (t.content_type || 'regular')">
									{{ t.content_type || 'regular' }}
								</span>
							</div>
							<div class="ts-meta">
								{{ t.pending }} pending ·
								avg {{ Math.round(t.avg_confidence * 100) }}% ·
								range {{ Math.round(t.min_confidence * 100) }}–{{ Math.round(t.max_confidence * 100) }}%
							</div>
						</div>
						<div class="ts-actions">
							<button
								class="btn btn-xs btn-success"
								:disabled="bulkBusy === t.tag_name + '|' + t.content_type"
								@click="reviewTag(t, true)"
								title="Approve all pending suggestions for this tag in this content type"
							>
								<font-awesome-icon :icon="['fas', 'check']" :spin="bulkBusy === t.tag_name + '|' + t.content_type" />
								Approve all
							</button>
							<button
								class="btn btn-xs btn-outline-danger"
								:disabled="bulkBusy === t.tag_name + '|' + t.content_type"
								@click="reviewTag(t, false)"
								title="Reject all pending suggestions for this tag in this content type"
							>
								<font-awesome-icon :icon="['fas', 'xmark']" />
								Reject all
							</button>
						</div>
					</div>
				</div>
			</div>

			<!-- Loading / empty -->
			<div v-if="loading" class="text-center py-5">
				<font-awesome-icon :icon="['fas', 'spinner']" spin size="2x" />
			</div>

			<div v-else-if="!filteredSuggestions.length" class="empty-state text-center py-5">
				<font-awesome-icon :icon="['fas', 'circle-check']" size="3x" class="mb-3 text-success" />
				<h4>Nothing to review</h4>
				<p class="text-muted">
					{{ stats.pending ? 'No suggestions match the current filters.' : 'Run a scan to generate suggestions.' }}
				</p>
			</div>

			<!-- Suggestion grid -->
			<div v-else class="suggestion-grid">
				<div
					v-for="sg in filteredSuggestions"
					:key="sg.id"
					class="suggestion-card"
					:class="{ selected: selectedIds.includes(sg.id) }"
					@click="toggleSelect(sg.id)"
				>
					<div class="card-thumb">
						<img
							v-if="sg.thumbnail_path"
							:src="getAssetURL(sg.thumbnail_path)"
							:alt="sg.video_title"
							loading="lazy"
							@error="$event.target.style.display = 'none'"
						/>
						<div v-else class="no-thumb">
							<font-awesome-icon :icon="['fas', 'film']" />
						</div>
						<div class="select-badge" v-if="selectedIds.includes(sg.id)">
							<font-awesome-icon :icon="['fas', 'check']" />
						</div>
					</div>
					<div class="card-body">
						<div class="tag-row">
							<span class="tag-pill">{{ sg.tag_name }}</span>
							<span class="content-type-badge" :class="'ct-' + (sg.content_type || 'regular')">
								{{ sg.content_type || 'regular' }}
							</span>
							<span class="confidence" :class="confClass(sg.confidence)">
								{{ Math.round(sg.confidence * 100) }}%
							</span>
						</div>
						<div class="video-title" :title="sg.video_title">{{ sg.video_title }}</div>
						<div class="reason">{{ sg.reason }}</div>
						<div class="card-actions">
							<button class="btn btn-xs btn-success" @click.stop="reviewOne(sg, true)">
								<font-awesome-icon :icon="['fas', 'check']" />
							</button>
							<button class="btn btn-xs btn-outline-danger" @click.stop="reviewOne(sg, false)">
								<font-awesome-icon :icon="['fas', 'xmark']" />
							</button>
							<router-link
								:to="`/watch/${sg.video_id}`"
								class="btn btn-xs btn-outline-secondary ms-auto"
								@click.stop
							>
								<font-awesome-icon :icon="['fas', 'play']" />
							</router-link>
						</div>
					</div>
				</div>
			</div>

			<!-- Pagination -->
			<div v-if="total > limit" class="d-flex justify-content-center align-items-center gap-3 mt-4">
				<button class="btn btn-sm btn-outline-secondary" :disabled="offset === 0" @click="prevPage">
					Previous
				</button>
				<span class="text-muted">
					{{ offset + 1 }}–{{ Math.min(offset + limit, total) }} of {{ total }}
				</span>
				<button class="btn btn-sm btn-outline-secondary" :disabled="offset + limit >= total" @click="nextPage">
					Next
				</button>
			</div>
		</div>

		<!-- Scan modal -->
		<div v-if="showScanModal" class="modal-backdrop-custom" @click.self="showScanModal = false">
			<div class="modal-box">
				<h4 class="mb-3">
					<font-awesome-icon :icon="['fas', 'magnifying-glass']" class="me-2" />
					Scan Videos
				</h4>
				<p class="text-muted small">
					Extracts 3 frames per video and asks the vision model what it sees. Roughly
					<b>$0.0001 per video</b>. Results become suggestions — nothing is tagged automatically.
				</p>
				<div class="mb-3">
					<label class="form-label">How many unscanned videos?</label>
					<input v-model.number="scanLimit" type="number" min="1" max="200" class="form-control" />
					<div class="form-text">{{ stats.videos_remaining || 0 }} videos have never been scanned.</div>
				</div>
				<div v-if="scanning" class="scan-progress mb-3">
					<div class="progress">
						<div class="progress-bar progress-bar-striped progress-bar-animated" :style="{ width: scanPercent + '%' }"></div>
					</div>
					<div class="small text-muted mt-1">
						{{ scanStatus.done }} / {{ scanStatus.total }} processed
						<span v-if="scanStatus.failed"> — {{ scanStatus.failed }} failed</span>
						<span v-if="scanStatus.cost_usd"> — ${{ scanStatus.cost_usd.toFixed(4) }}</span>
					</div>
				</div>
				<div v-if="scanResult" class="alert alert-success py-2 small">
					Scanned {{ scanResult.succeeded }}, failed {{ scanResult.failed }} — cost ${{ (scanResult.cost_usd || 0).toFixed(4) }}
				</div>
				<div class="d-flex justify-content-end gap-2">
					<button class="btn btn-secondary" @click="showScanModal = false" :disabled="scanning">Close</button>
					<button v-if="scanning" class="btn btn-outline-danger" @click="stopScan">
						<font-awesome-icon :icon="['fas', 'stop']" class="me-2" />
						Stop
					</button>
					<button v-else class="btn btn-primary" @click="runScan">
						<font-awesome-icon :icon="['fas', 'play']" class="me-2" />
						Start Scan
					</button>
				</div>
			</div>
		</div>
	</div>
</template>

<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { visualTagsAPI, getAssetURL } from '@/services/api'

const loading = ref(false)
const loadingStats = ref(false)
const reviewing = ref(false)
const suggestions = ref([])
const total = ref(0)
const limit = ref(48)
const offset = ref(0)
const minConfidence = ref(0)
const tagFilter = ref('')
const selectedIds = ref([])
const stats = ref({})
const tagSummaries = ref([])
const bulkBusy = ref('')

const showScanModal = ref(false)
const scanLimit = ref(25)
const scanning = ref(false)
const scanStatus = ref({ done: 0, total: 0, failed: 0, cost_usd: 0 })
const scanResult = ref(null)
let scanPollTimer = null

const scanPercent = computed(() =>
	scanStatus.value.total ? Math.round((scanStatus.value.done / scanStatus.value.total) * 100) : 0
)

const availableTags = computed(() => {
	const set = new Set(suggestions.value.map((s) => s.tag_name))
	return [...set].sort()
})

const filteredSuggestions = computed(() => {
	if (!tagFilter.value) return suggestions.value
	return suggestions.value.filter((s) => s.tag_name === tagFilter.value)
})

function confClass(c) {
	if (c >= 0.85) return 'high'
	if (c >= 0.7) return 'medium'
	return 'low'
}

function toggleSelect(id) {
	const i = selectedIds.value.indexOf(id)
	if (i >= 0) selectedIds.value.splice(i, 1)
	else selectedIds.value.push(id)
}

async function loadStats() {
	loadingStats.value = true
	try {
		const res = await visualTagsAPI.getStats()
		stats.value = res.data || {}
	} catch (e) {
		console.error('Failed to load vision stats', e)
	} finally {
		loadingStats.value = false
	}
}

async function loadTagSummaries() {
	try {
		const res = await visualTagsAPI.getTagSummary()
		const payload = res?.data ?? res
		tagSummaries.value = payload?.tags || []
	} catch (e) {
		console.error('Failed to load tag summaries', e)
	}
}

async function reviewTag(t, approve) {
	const verb = approve ? 'Approve' : 'Reject'
	const count = t.pending
	const ct = t.content_type || 'regular'
	if (!confirm(`${verb} all ${count} pending "${t.tag_name}" (${ct}) suggestions?`)) return
	bulkBusy.value = t.tag_name + '|' + ct
	try {
		const res = await visualTagsAPI.reviewByTag(t.tag_name, ct, approve, 0)
		const payload = res?.data ?? res
		const applied = payload?.applied ?? 0
		await Promise.all([loadSuggestions(), loadStats(), loadTagSummaries()])
		alert(`${verb}d ${applied} suggestion${applied === 1 ? '' : 's'} for "${t.tag_name}" (${ct})`)
	} catch (e) {
		console.error('Bulk review failed', e)
		alert('Bulk review failed: ' + (e.message || e))
	} finally {
		bulkBusy.value = ''
	}
}

async function loadSuggestions() {
	loading.value = true
	try {
		const res = await visualTagsAPI.getSuggestions({
			limit: limit.value,
			offset: offset.value,
			min_confidence: minConfidence.value,
		})
		// The axios interceptor already unwraps response.data, so `res` is the
		// API envelope {success, message, data:{suggestions, total}}.
		const payload = res?.data ?? res
		suggestions.value = payload?.suggestions || []
		total.value = payload?.total || 0
		selectedIds.value = []
	} catch (e) {
		console.error('Failed to load suggestions', e)
	} finally {
		loading.value = false
	}
}

function reload() {
	offset.value = 0
	loadSuggestions()
}

function prevPage() {
	offset.value = Math.max(0, offset.value - limit.value)
	loadSuggestions()
}

function nextPage() {
	offset.value += limit.value
	loadSuggestions()
}

async function review(approve) {
	if (!selectedIds.value.length) return
	reviewing.value = true
	try {
		await visualTagsAPI.review([...selectedIds.value], approve)
		await Promise.all([loadSuggestions(), loadStats()])
	} catch (e) {
		console.error('Review failed', e)
		alert('Review failed: ' + (e.message || e))
	} finally {
		reviewing.value = false
	}
}

async function reviewOne(sg, approve) {
	reviewing.value = true
	try {
		await visualTagsAPI.review([sg.id], approve)
		await Promise.all([loadSuggestions(), loadStats()])
	} catch (e) {
		console.error('Review failed', e)
	} finally {
		reviewing.value = false
	}
}

async function runScan() {
	scanResult.value = null
	try {
		const res = await visualTagsAPI.startScan({ limit: scanLimit.value })
		const st = res.data || res
		scanStatus.value = { done: 0, total: st.total || scanLimit.value, failed: 0, cost_usd: 0 }
		scanning.value = true
		startPolling()
	} catch (e) {
		console.error('Scan failed to start', e)
		alert('Could not start scan: ' + (e.message || e))
	}
}

function startPolling() {
	stopPolling()
	scanPollTimer = setInterval(async () => {
		try {
			const res = await visualTagsAPI.getScanStatus()
			const st = res.data || res
			scanStatus.value = {
				done: st.done || 0,
				total: st.total || 0,
				failed: st.failed || 0,
				cost_usd: st.cost_usd || 0,
			}
			if (!st.running) {
				scanning.value = false
				scanResult.value = {
					succeeded: st.succeeded || 0,
					failed: st.failed || 0,
					cost_usd: st.cost_usd || 0,
				}
				stopPolling()
				await Promise.all([loadSuggestions(), loadStats()])
			}
		} catch (e) {
			console.error('Scan status poll failed', e)
		}
	}, 2000)
}

function stopPolling() {
	if (scanPollTimer) {
		clearInterval(scanPollTimer)
		scanPollTimer = null
	}
}

async function stopScan() {
	try {
		await visualTagsAPI.stopScan()
	} catch (e) {
		console.error('Failed to stop scan', e)
	}
}

// Resume polling if a scan is already running when the page loads.
async function checkRunningScan() {
	try {
		const res = await visualTagsAPI.getScanStatus()
		const st = res.data || res
		if (st.running) {
			scanning.value = true
			scanStatus.value = {
				done: st.done || 0,
				total: st.total || 0,
				failed: st.failed || 0,
				cost_usd: st.cost_usd || 0,
			}
			showScanModal.value = true
			startPolling()
		}
	} catch (e) {
		// No scan running — nothing to resume.
	}
}

onMounted(() => {
	loadStats()
	loadSuggestions()
	loadTagSummaries()
	checkRunningScan()
})

onUnmounted(() => {
	stopPolling()
})
</script>

<style scoped>
.visual-review-page {
	min-height: 100vh;
	background: var(--bg-primary, #1a1a1a);
	color: var(--text-primary, #e0e0e0);
}

.page-header {
	display: flex;
	justify-content: space-between;
	align-items: flex-start;
	gap: 1rem;
	flex-wrap: wrap;
}

.page-header h1 {
	font-size: 1.75rem;
	margin: 0;
}

.stats-row {
	display: grid;
	grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
	gap: 1rem;
}

.stat-card {
	background: var(--bg-secondary, #252525);
	border: 1px solid var(--border-color, #333);
	border-radius: 8px;
	padding: 1rem;
	text-align: center;
}

.stat-card.highlight {
	border-color: #0d6efd;
	box-shadow: 0 0 0 1px rgba(13, 110, 253, 0.3);
}

.stat-value {
	font-size: 1.5rem;
	font-weight: 700;
}

.stat-label {
	font-size: 0.75rem;
	text-transform: uppercase;
	letter-spacing: 0.05em;
	color: var(--text-muted, #888);
}

.toolbar {
	background: var(--bg-secondary, #252525);
	border: 1px solid var(--border-color, #333);
	border-radius: 8px;
	padding: 0.75rem 1rem;
}

.filter-group {
	display: flex;
	align-items: center;
}

.filter-group .form-select {
	width: auto;
	min-width: 110px;
}

.suggestion-grid {
	display: grid;
	grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
	gap: 1rem;
}

.suggestion-card {
	background: var(--bg-secondary, #252525);
	border: 2px solid var(--border-color, #333);
	border-radius: 8px;
	overflow: hidden;
	cursor: pointer;
	transition: border-color 0.15s, transform 0.15s;
}

.suggestion-card:hover {
	border-color: #555;
	transform: translateY(-2px);
}

.suggestion-card.selected {
	border-color: #198754;
	box-shadow: 0 0 0 2px rgba(25, 135, 84, 0.3);
}

.card-thumb {
	position: relative;
	aspect-ratio: 16 / 9;
	background: #111;
	overflow: hidden;
}

.card-thumb img {
	width: 100%;
	height: 100%;
	object-fit: cover;
}

.no-thumb {
	display: flex;
	align-items: center;
	justify-content: center;
	height: 100%;
	color: #444;
	font-size: 2rem;
}

.select-badge {
	position: absolute;
	top: 6px;
	right: 6px;
	background: #198754;
	color: #fff;
	width: 24px;
	height: 24px;
	border-radius: 50%;
	display: flex;
	align-items: center;
	justify-content: center;
	font-size: 0.75rem;
}

.card-body {
	padding: 0.6rem 0.75rem;
}

.tag-row {
	display: flex;
	align-items: center;
	gap: 0.4rem;
	margin-bottom: 0.35rem;
}

.tag-pill {
	background: #0d6efd;
	color: #fff;
	font-size: 0.75rem;
	font-weight: 600;
	padding: 0.15rem 0.5rem;
	border-radius: 999px;
}

/* Content-type badge — the same tag name can exist in several taxonomies,
   so every suggestion states which one it belongs to. */
.content-type-badge {
	font-size: 0.62rem;
	font-weight: 700;
	text-transform: uppercase;
	letter-spacing: 0.03em;
	padding: 0.1rem 0.35rem;
	border-radius: 4px;
	border: 1px solid transparent;
	white-space: nowrap;
}

.content-type-badge.ct-regular {
	background: rgba(13, 110, 253, 0.15);
	color: #6ea8fe;
	border-color: rgba(13, 110, 253, 0.4);
}

.content-type-badge.ct-zoo {
	background: rgba(220, 53, 69, 0.15);
	color: #ea868f;
	border-color: rgba(220, 53, 69, 0.4);
}

.content-type-badge.ct-3d {
	background: rgba(25, 135, 84, 0.15);
	color: #75b798;
	border-color: rgba(25, 135, 84, 0.4);
}

.confidence {
	font-size: 0.7rem;
	font-weight: 700;
	padding: 0.1rem 0.4rem;
	border-radius: 4px;
}

.confidence.high {
	background: rgba(25, 135, 84, 0.2);
	color: #4ade80;
}

.confidence.medium {
	background: rgba(255, 193, 7, 0.2);
	color: #fbbf24;
}

.confidence.low {
	background: rgba(220, 53, 69, 0.2);
	color: #f87171;
}

.video-title {
	font-size: 0.8rem;
	font-weight: 500;
	white-space: nowrap;
	overflow: hidden;
	text-overflow: ellipsis;
	margin-bottom: 0.25rem;
}

.reason {
	font-size: 0.7rem;
	color: var(--text-muted, #888);
	margin-bottom: 0.5rem;
	display: -webkit-box;
	-webkit-line-clamp: 2;
	line-clamp: 2;
	-webkit-box-orient: vertical;
	overflow: hidden;
}

.card-actions {
	display: flex;
	gap: 0.35rem;
}

.btn-xs {
	padding: 0.15rem 0.45rem;
	font-size: 0.7rem;
	line-height: 1.2;
}

.modal-backdrop-custom {
	position: fixed;
	inset: 0;
	background: rgba(0, 0, 0, 0.7);
	display: flex;
	align-items: center;
	justify-content: center;
	z-index: 1050;
}

.modal-box {
	background: var(--bg-secondary, #252525);
	border: 1px solid var(--border-color, #333);
	border-radius: 10px;
	padding: 1.5rem;
	width: min(480px, 92vw);
}

.empty-state {
	color: var(--text-muted, #888);
}

.tag-summary-panel {
	background: var(--bg-secondary, #252525);
	border: 1px solid var(--border-color, #333);
	border-radius: 8px;
	padding: 1rem;
}

.panel-header {
	display: flex;
	align-items: baseline;
	justify-content: space-between;
	gap: 1rem;
	margin-bottom: 0.75rem;
	flex-wrap: wrap;
}

.tag-summary-list {
	display: flex;
	flex-direction: column;
	gap: 0.5rem;
	max-height: 340px;
	overflow-y: auto;
}

.tag-summary-row {
	display: flex;
	align-items: center;
	gap: 0.75rem;
	padding: 0.5rem 0.6rem;
	background: var(--bg-primary, #1a1a1a);
	border: 1px solid var(--border-color, #333);
	border-radius: 6px;
}

.ts-thumb {
	width: 64px;
	height: 36px;
	flex-shrink: 0;
	background: #111;
	border-radius: 4px;
	overflow: hidden;
	display: flex;
	align-items: center;
	justify-content: center;
	color: #444;
}

.ts-thumb img {
	width: 100%;
	height: 100%;
	object-fit: cover;
}

.ts-info {
	flex: 1;
	min-width: 0;
}

.ts-name {
	font-weight: 600;
	font-size: 0.9rem;
	display: flex;
	align-items: center;
	gap: 0.4rem;
	flex-wrap: wrap;
}

.ts-meta {
	font-size: 0.72rem;
	color: var(--text-muted, #888);
}

.ts-actions {
	display: flex;
	gap: 0.35rem;
	flex-shrink: 0;
}
</style>
