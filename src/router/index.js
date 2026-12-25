import { createRouter, createWebHistory } from 'vue-router'

const routes = [
	{
		path: '/',
		name: 'Home',
		component: () => import(/* webpackChunkName: "home" */ '@/views/HomePage.vue'),
	},
	{
		path: '/performers',
		name: 'Performers',
		component: () => import(/* webpackChunkName: "performers" */ '@/views/PerformersPage.vue'),
	},
	{
		path: '/performers/:id',
		name: 'PerformerDetails',
		component: () => import(/* webpackChunkName: "performer-details" */ '@/views/PerformerDetailsPage.vue'),
	},
	{
		path: '/videos',
		name: 'Videos',
		component: () => import(/* webpackChunkName: "videos" */ '@/views/VideosPage.vue'),
	},
	{
		path: '/watch/:id',
		name: 'VideoPlayer',
		component: () => import(/* webpackChunkName: "video-player" */ '@/views/VideoPlayerPage.vue'),
	},
	{
		path: '/watch/scraped/:id',
		name: 'ScrapedVideoPlayer',
		component: () => import(/* webpackChunkName: "video-player" */ '@/views/VideoPlayerPage.vue'),
	},
	{
		path: '/libraries',
		name: 'Libraries',
		component: () => import(/* webpackChunkName: "libraries" */ '@/views/LibrariesPage.vue'),
	},
	{
		path: '/browser',
		name: 'Browser',
		component: () => import(/* webpackChunkName: "browser" */ '@/views/BrowserPage.vue'),
	},
	{
		path: '/studios',
		name: 'Studios',
		component: () => import(/* webpackChunkName: "studios" */ '@/views/StudiosPage.vue'),
	},
	{
		path: '/tags',
		name: 'Tags',
		component: () => import(/* webpackChunkName: "tags" */ '@/views/TagsPage.vue'),
	},
	{
		path: '/visual-tags',
		name: 'VisualTags',
		component: () => import(/* webpackChunkName: "visual-tags" */ '@/views/VisualTagReviewPage.vue'),
	},
	{
		path: '/activity',
		name: 'Activity',
		component: () => import(/* webpackChunkName: "activity" */ '@/views/ActivityPage.vue'),
	},
	{
		path: '/settings',
		name: 'Settings',
		component: () => import(/* webpackChunkName: "settings" */ '@/views/SettingsPage.vue'),
	},
	{
		path: '/tasks',
		name: 'Tasks',
		component: () => import(/* webpackChunkName: "tasks" */ '@/views/TasksPage.vue'),
	},
	{
		path: '/edit-list',
		name: 'EditList',
		component: () => import(/* webpackChunkName: "edit-list" */ '@/views/EditListPage.vue'),
	},
	{
		path: '/scraper',
		name: 'Scraper',
		component: () => import(/* webpackChunkName: "scraper" */ '@/views/ScraperPage.vue'),
	},
	{
		path: '/scraper/:id',
		name: 'ScraperThread',
		component: () => import(/* webpackChunkName: "scraper-thread" */ '@/views/ScraperThreadPage.vue'),
	},
	{
		path: '/system-health',
		name: 'SystemHealth',
		component: () => import(/* webpackChunkName: "system-health" */ '@/views/SystemHealthPage.vue'),
	},
	{
		path: '/backups',
		name: 'Backups',
		component: () => import(/* webpackChunkName: "backups" */ '@/views/BackupsPage.vue'),
	},
	{
		path: '/jdownloader',
		name: 'JDownloader',
		component: () => import(/* webpackChunkName: "jdownloader" */ '@/views/JDownloaderPage.vue'),
	},
	{
		path: '/ai',
		name: 'AI',
		component: () => import(/* webpackChunkName: "ai" */ '@/views/AIPage.vue'),
	},
	{
		path: '/analyzer',
		name: 'Analyzer',
		component: () => import(/* webpackChunkName: "analyzer" */ '@/views/VideoAnalyzerPage.vue'),
	},
	{
		path: '/redirect',
		name: 'Redirect',
		beforeEnter: (to) => {
			const encodedUrl = to.query.to
			const method = to.query.m
			if (encodedUrl) {
				let targetUrl = encodedUrl
				if (method === 'b64') {
					try {
						targetUrl = atob(encodedUrl)
					} catch (e) {
						return '/'
					}
				}
				window.location.href = targetUrl
				return false // Prevent navigation
			}
			return '/'
		},
		component: { template: '<div>Redirecting...</div>' },
	},
]

const router = createRouter({
	history: createWebHistory(process.env.BASE_URL),
	routes,
	scrollBehavior(to, from, savedPosition) {
		if (savedPosition) {
			return savedPosition
		}
		return { top: 0 }
	},
})

export default router
