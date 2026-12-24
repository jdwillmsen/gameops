// Package cameraroutes names the files a unit serves under /v1/camera/. The
// console's proxy publishes only what is listed here, so a file the camera page
// needs and this list lacks leaves the public page broken.
package cameraroutes

// Files is every route below /v1/camera/.
var Files = []string{
	"ws", "stats",
	"mesher.js", "entities.js", "sky.js", "equip.js", "molang.js", "quality.js", "blockent.js",
	"atlas.png", "atlas.json", "items.png", "items.json",
	"entities.png", "entities.json", "pack.png", "pack.json",
}
