# Publishing Druid CLI

The native release job builds the binaries, packs the Node launcher and tests
a local offline installation before creating a GitHub Release. The npm job
downloads those assets, verifies SHA256SUMS and publishes platform packages
before the launcher. Set the repository secret NPM_TOKEN to a token allowed
to publish all six public packages in the @highcard-dev scope.

If the npm job fails after the GitHub Release, retry just the npm workflow
on master with the same tag and make_latest value. It verifies already published
tarballs by integrity before skipping them. A release with make_latest false
uses the staged npm tag.
