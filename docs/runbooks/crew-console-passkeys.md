# Crew console passkeys: invites and recovery

Signing in to the crew console takes a passkey, and a passkey is made with a
one-time invite. Invites are credentials: never paste one into a chat, ticket
or log, and agents do not create or read real ones.

## Add a device, or a new person

Sign in with your passkey, open **Passkeys** in the console header, pick who the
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

## Remove a lost or stolen passkey

Sign in and open **Passkeys** in the console header. The list shows each
passkey's operator, when it was made and last used, and which passkey invited
it. **Remove** takes that passkey and every one enrolled from it, directly or
through others, shows the whole list first, and then asks for your own passkey.

- Any operator may remove any passkey.
- The sessions of removed passkeys end at once and their unused invites stop
  working.
- A removal that would leave no passkey is refused.
- Removing the passkey you are signed in with, or one it was enrolled from,
  signs you out. Get back in with another passkey or a new invite.
- A passkey sign-in proves itself by using that passkey. An Xbox sign-in has no
  passkey to use, so it can remove only within ten minutes of signing in.

A lost device takes the passkeys enrolled from it with it, including other
devices of yours that it invited. If it was the first one, everything may
descend from it and the page will refuse: add a passkey from a new Secret code
first (below), which nothing invited, then remove the old one.

When removing an operator, take them out of `CREW_OPERATORS` and remove their
entry in `CREW_XBOX_ACCOUNTS`, or crew-control will not start while Xbox sign-in
is on. Then remove their passkeys.

The log events are `passkeys_removed` (`key` is the passkey that asked,
`removed` what went) and `passkey_removal_refused`.

## Lost passkey

1. **You have another device with a passkey.** Sign out and in again on it,
   make an invite for yourself, enrol the new device, then remove the lost one
   from a passkey that was not enrolled from it.
2. **You do not, and you have not used your Secret code.** The owner prints it
   with `~/crew-invite-link.sh`.
3. **Otherwise** another operator removes your old passkey on the page and
   invites you if you have no Xbox account listed, or the owner puts a new code
   for you in the invites Secret and prints it.

## A thief removed your passkey

Act at once: whoever holds the other passkey can do anything an operator can.

1. The owner puts a new code in the invites Secret and prints it with
   `~/crew-invite-link.sh`. Enrol with it. A passkey made this way was invited
   by nobody, so removing the thief's cannot take it along.
2. Open **Passkeys** and remove the thief's. The log line `passkeys_removed`
   names the passkey they used (`key`). Check the rest of the list too.
3. Still signed in with the new passkey from step 1, remove every passkey you
   had before it. This signs out any copy of your old sign-ins with them and
   cancels invites made with them. Devices and people you added from those
   passkeys go too; the page lists them first. Add them again from the new one.
   Signing out and in again is not enough: it leaves a copied sign-in working
   for up to 30 days from when it began.

An invite made with another operator's surviving passkey outlives step 3: that
operator, or you, must remove that passkey too.

Removing passkeys does not end a copied Xbox sign-in. It ends when you sign out
of the very sign-in that was copied, when the account is taken out of
`CREW_XBOX_ACCOUNTS` or Xbox sign-in is switched off (deployment changes; put
back within about a week, the copy can work again), or 30 days after it began.

If enrolling answers that the operator has the maximum number of passkeys, or
the page will not remove, or the thief keeps removing yours, empty the file
(next section) and enrol everyone again from new Secret codes.

## By hand

The files are in `DATA_DIR` (`/data`) of the crew-control pod. The image has no
shell, so attach one to the running container; it runs as the pod's user:

```sh
kubectl -n <namespace> debug -it <crew-control pod> \
  --image=busybox:1.37 --target=crew-control -- sh
cd /proc/1/root/data
cp passkeys.json passkeys.json.bak
```

A change to `passkeys.json` counts at the next request, with no restart.

**Remove every passkey**, the quickest way to shut a thief out:

```sh
echo '[]' > passkeys.json
```

Everyone with a passkey is signed out, and invites made in the console stop
working. Put a new code in the invites Secret for each operator and enrol
again. Xbox sign-ins are not affected.

**Remove only some.** `passkeys.json` holds one entry per passkey with `name`,
`operator`, `created` and `lastUsed`, and one enrolled from a console invite
has `invitedBy`, the name of the passkey that made it.
`passkey-lineage.json` keeps `invitedBy` for every passkey ever enrolled,
including passkeys since removed.

1. Note the `name` of the lost entry.
2. List every entry whose `invitedBy` is that name, whichever operator it is
   for, then every entry invited by those, until none is left. Follow names
   through `passkey-lineage.json`, which still links them when one in the
   middle is gone. Keep one only if its holder recognises it.
3. A passkey removed by hand before `passkey-lineage.json` existed is linked
   only in the `operator_enrolled` log events, where `key` is the new
   passkey's name. Follow `invitedBy` there too, as far back as the logs go.
4. Delete the whole set from `passkeys.json` in one edit, and leave
   `passkey-lineage.json` as it is. One left behind, even for a moment, can
   invite another. Read the file again just before and just after the edit: if
   a new entry has an `invitedBy` in the set, remove it and follow its invites
   too.
5. When removing an operator, take them out of `CREW_OPERATORS` and remove
   their entry in `CREW_XBOX_ACCOUNTS`, or crew-control will not start while
   Xbox sign-in is on. Then do steps 1 to 4 for each of their passkeys.

Keep the files valid JSON. If `passkeys.json` stops parsing, everyone is signed
out and nobody can enrol until it is fixed. If `passkey-lineage.json` does, the
log says `passkey_lineage_unsaved` and the page refuses to remove anything:
repair it, or move it aside, after which it is rebuilt from `passkeys.json` and
forgets links through passkeys already removed. An operator holds at most five.

The log events `invite_issued` and `operator_enrolled` carry the same names.
An entry without `invitedBy` came from the invites Secret, or was made before
names were recorded.

If `invite_withdraw_failed` was logged, the invite may still be on disk. After
a restart it works again until its hour ends, unless another invite was saved
first. Removing the passkey that made it stops it.

## Before rolling crew-control back

Copy `passkeys.json` and `passkey-lineage.json` first. Versions before 1.55.0
do not know `name` or `invitedBy`, and drop both from `passkeys.json` at the
next sign-in or enrolment. They leave `passkey-lineage.json` alone, so a later
upgrade restores both for passkeys it had recorded. Passkeys enrolled while
rolled back have no inviter on record. Do not put a copy back over
`passkeys.json`: that would restore removed passkeys.
