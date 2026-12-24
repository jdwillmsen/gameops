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
- Removing the passkey that made an invite withdraws the invite.

## The first passkey

With nobody signed in there is nobody to make an invite. The owner reads the
operator's code from the invites Secret, in their own terminal:
`~/crew-invite-link.sh [owner|josh]` on the devbox prints the link.

## Lost passkey

1. **You still have another device that is signed in.** Make an invite for
   yourself and enrol the new device.
2. **You do not, and you have not used your Secret code.** The owner prints it
   with `~/crew-invite-link.sh`.
3. **Otherwise** the owner removes your old entries (next section), after which
   another operator can invite you if you have no Xbox account listed, or the
   owner puts a new code for you in the
   invites Secret and prints it.

## Remove a lost or stolen passkey

Its sessions end at the next request, and so do invites it made. In the
crew-control pod, `passkeys.json` in `DATA_DIR` (`/data`) holds one entry per
passkey with `operator`, `created` and `lastUsed`. Delete the lost one and
keep the file valid JSON: if it stops parsing, everyone is signed out and
nobody can enrol until it is fixed. An operator holds at most five.

The log events `invite_issued` (`operator` made it, `for` whom) and
`operator_enrolled` show who was let in. An invite or enrolment
you do not recognise means a passkey to remove.
