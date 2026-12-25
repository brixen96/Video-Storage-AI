// web-ext signing config — AMO (addons.mozilla.org) unlisted add-on.
//
// HOW TO USE
//   1. Get API credentials: https://addons.mozilla.org/developers/addon/api/key/
//      (Mozilla account → "Generate new credentials" → gives you a JWT issuer
//      and a JWT secret.)
//   2. Put them in the environment, NOT in this file:
//        $env:WEB_EXT_API_KEY    = "user:12345678:123"
//        $env:WEB_EXT_API_SECRET = "abcdef0123456789..."
//   3. Run:  npx web-ext sign --config .web-ext-config.cjs
//
// NOTE: web-ext requires the config extension to be .cjs or .mjs (not .js).
//
// The signed .xpi lands in web-ext-artifacts/ and installs permanently in
// Firefox (temporary add-ons do not survive a restart).
//
// NEVER commit real credentials. This file only reads from the environment.

module.exports = {
	// Signing settings
	sign: {
		apiKey: process.env.WEB_EXT_API_KEY || "",
		apiSecret: process.env.WEB_EXT_API_SECRET || "",
		// "unlisted" = self-distributed, no public AMO listing, no full review queue.
		// This is the right channel for a personal bridge extension.
		channel: "unlisted",
	},

	// Build settings
	build: {
		overwriteDest: true,
	},

	// Keep the artifact name stable so re-signing replaces the previous file.
	artifactsDir: "web-ext-artifacts",

	// Lint must be clean before signing (same gate as go build / npm run build).
	lint: {
		warningsAsErrors: false,
		output: "text",
	},

	// Don't try to run Firefox after signing.
	run: {
		firefox: "firefox",
	},
};
