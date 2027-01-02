# minecraft/pkg

Shared Go libraries for Minecraft components. Any package may import these. Code that only `minecraft/` may import lives in [`../internal/`](../internal/).

| Package | What it does | Imported by |
| --- | --- | --- |
| `cameraroutes` | Names the files a unit serves under `/v1/camera/`. The console proxy publishes only this list. | crew-control; crew tests |
| `playerdata` | Reads a player's vitals, inventory, death and sleep from a copy of a Bedrock world save, never from the live server. | crew, crew-control, mcmap |
| `worldview` | Opens a Bedrock world's LevelDB for a reader without writing into the world. | agent, crew, crew-control, mcmap |
| `xbox` | Turns a Microsoft sign-in into the Xbox profile's XUID and gamertag, and keeps none of the tokens it passes through. | crew-control, mcmap |
