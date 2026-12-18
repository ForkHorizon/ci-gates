// Finds, follows and removes a session's target for one repository and branch, under the session file's lock.
package hook

// currentTarget is the session's target for st's branch, if it still names st's head.
func currentTarget(session string, st sessionTarget) (sessionTarget, bool) {
	for _, t := range readSession(session) {
		if sameTarget(t, st) {
			return t, t.Head == st.Head
		}
	}
	return sessionTarget{}, false
}

// followTarget is the branch's target this waiter waits for: its own head, or the older target put back because
// its head was not on the remote (a restore never moves pushedAt forward; a newer push always does).
func followTarget(session string, st sessionTarget) (sessionTarget, bool) {
	for _, t := range readSession(session) {
		if sameTarget(t, st) {
			return t, t.Head == st.Head || t.PushedAt < st.PushedAt
		}
	}
	return sessionTarget{}, false
}

// superseded: the session's target for this branch is gone or names another head.
func superseded(session string, st sessionTarget) bool {
	_, ok := currentTarget(session, st)
	return !ok
}

func dropTarget(session string, st sessionTarget) (bool, error) {
	removed, _, err := replaceTarget(session, st, false)
	return removed, err
}

// replaceTarget removes st if the session still has it as pushed; with restore it puts back the target st
// replaced (a head not on the remote) and returns it.
func replaceTarget(session string, st sessionTarget, restore bool) (bool, sessionTarget, error) {
	removed, restored := false, sessionTarget{}
	err := updateSession(session, func(current []sessionTarget) []sessionTarget {
		kept := []sessionTarget{}
		for _, t := range current {
			if sameTarget(t, st) && t.Head == st.Head && t.PushedAt == st.PushedAt {
				removed = true
				if restore && t.Previous != nil {
					restored = *t.Previous
					kept = append(kept, restored)
				}
				continue
			}
			kept = append(kept, t)
		}
		return kept
	})
	if err != nil {
		return false, sessionTarget{}, err
	}
	return removed, restored, nil
}
