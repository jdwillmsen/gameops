# Crew console passkeys: invites and recovery

Signing in to the crew console takes a passkey, and a passkey is made with a
one-time invite. Invites are credentials: never paste one into a chat, ticket
or log, and agents do not create or read real ones.

## Add a device, or a new person

Sign in with your passkey, open **Invite** in the console header, pick who the
invite is for and press **Create invite link**. Open the link on the new
device, or send it to that person only.

- It works once and for one hour. Making another for the same operator
  replaces it.
- It can be made only within ten minutes of signing in, and only from a
  passkey sign-in. Sign out and in again if the page refuses.
- You can always invite another device of your own. You can invite someone
  else only while they hold no passkey and have no Xbox account listed.
- The person must already be listed in `CREW_OPERATORS`. Adding an operator is
  a deployment change.
- Signing out, or removing the passkey that made it, withdraws an invite that
  has not been used.
- Xbox sign-in being switched off hides which operators use it: while it is
  off, an operator who only ever used Xbox counts as having no way in.

## The first passkey

With nobody signed in there is nobody to make an invite. The owner reads the
operator's code from the invites Secret, in their own terminal:
`~/crew-invite-link.sh [owner|josh]` on the devbox prints the link.

## Lost passkey

1. **You have another device with a passkey.** Sign out and in again on it,
   make an invite for yourself and enrol the new device.
2. **You do not, and you have not used your Secret code.** The owner prints it
   with `~/crew-invite-link.sh`.
3. **Otherwise** the owner removes your old entries (next section), after which
   another operator can invite you if you have no Xbox account listed, or the
   owner puts a new code for you in the
   invites Secret and prints it.

## Remove a lost or stolen passkey

In the crew-control pod, `passkeys.json` in `DATA_DIR` (`/data`) holds one
entry per passkey with `operator`, `created` and `lastUsed`. A removed entry's
sessions end at the next request. Keep the file valid JSON: if it stops
parsing, everyone is signed out and nobody can enrol until it is fixed. An
operator holds at most five.

**Removing one entry is not enough after a theft, or when removing an
operator.** A passkey can invite more passkeys, and removing it does not
remove those already enrolled. Whoever held it may have others that stay
signed in.

Each entry has a `name`, and one enrolled from an invite made in the console
has `invitedBy`, the name of the passkey that made it.

1. Note the `name` of the lost entry.
2. List every entry whose `invitedBy` is that name, whichever operator it is
   for, then every entry invited by those, until none is left. Keep one only if
   its holder recognises it.
3. If a passkey was removed earlier, the entries it invited still name it, but
   the file no longer says who invited it, so the links stop there. Follow
   `invitedBy` in the `operator_enrolled` log events too, where `key` is the
   new passkey's name, as far back as the logs go.
4. Delete the whole set in one edit. One left behind, even for a moment, can
   invite another. Read the file again just before and just after the edit: if
   a new entry has an `invitedBy` in the set, remove it and follow its invites
   too.
5. When removing an operator, take them out of `CREW_OPERATORS` and remove
   their entry in `CREW_XBOX_ACCOUNTS`, or crew-control will not start while
   Xbox sign-in is on. Then do steps 1 to 4 for each of their passkeys.

The log events `invite_issued` and `operator_enrolled` carry the same names.
An entry without `invitedBy` came from the invites Secret, or was made before
names were recorded.

If `invite_withdraw_failed` was logged, the invite may still be on disk. After
a restart it works again until its hour ends, unless another invite was saved
first. Removing the passkey that made it stops it.

## Before rolling crew-control back

Versions before 1.55.0 do not know `name` or `invitedBy`, and drop both from
`passkeys.json` at the next sign-in or enrolment. Copy the file first. After a
later upgrade, `name` returns at the first sign-in or enrolment, but
`invitedBy` does not. Read the links from the copy, and do not put it back over
the file: that would restore removed passkeys.
