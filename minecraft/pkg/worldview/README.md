# worldview

Opens a Bedrock world's LevelDB for a reader, without writing into the world.
The reader sees every write the server would replay from its logs, including
the ones goleveldb on its own skips.

## Memory

The live logs are held in memory while the world is open, so memory grows with
their size. Measured: with a 2.4 MB log the mob census peaked at about 50 MB;
with a 103 MB log it peaked at 486 MB, close to a 512 MiB limit.
