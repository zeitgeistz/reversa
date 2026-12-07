# Recovery runbook

1. Keep the same state directory and target database. Run `status RUN_ID`. If another process is active, wait or request `pause RUN_ID`; don't delete the lock file.
2. A `forward_intent` or `rollback_intent` indicates a write may have occurred. Use `resume RUN_ID` to reconcile with the same provider identity. A matching live receipt advances the journal without repeating the write. If there is authoritative evidence that the write did not commit and attempts remain, the engine can try with the same token.
3. If the provider reports drift or cannot prove the outcome, stop. Keep the journal and receipt DB. Inspect the affected key and recent target activity. Do not restore using a stale snapshot or delete receipts to make a run proceed. If retries are exhausted, intact verified steps can be rolled back; plan any new work from current state.
4. `rollback RUN_ID` starts reverse-order compensation; `resume RUN_ID` continues an interrupted rollback. A conflict protects the later external change. It does not imply that earlier compensation steps were undone.
5. Run `verify RUN_ID` on a completed run. It confirms the reported state at verification time and reports drift as an error.

Back up both SQLite databases using a coordinated, quiesced backup and SQLite's online backup API or a verified offline copy after clean close. Do not copy just the main file from a running WAL database. Restoring only one database invalidates recovery evidence. Preserve permissions and use a new state namespace when deliberate restores are necessary. Practice recovery in a disposable target before operational use.
