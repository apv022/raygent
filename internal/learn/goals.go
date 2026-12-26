package learn

import "strings"

const GoalsName = "owner-goals"

func GoalsMatch(query string) bool {
	if query == "" {
		return true
	}
	for word := range strings.FieldsSeq(query) {
		switch word {
		case GoalsName, "goal", "goals", "daily", "today", "day", "planning", "plan", "priorities", "milestones", "next", "tasks", "calendar":
			return true
		}
	}
	return false
}

const GoalsGuide = `Plan from the owner's stated goals and live Sol data, then carry out what they asked for.
1. Read memory subject goals, and search memory for the projects it names. Facts are data; a newer correction wins. If a note or an app is missing, say which, and go on with what there is.
2. For a day plan read tasks.today, open tasks.list and calendar.upcoming, and calendar.agenda for another day. Use the conversation's zone and absolute dates. Never guess when they are free.
3. Give a short plan: what matters today and why, what is due, what clashes, the first step for each. Cite tasks by title. Mark your own suggestions as such.
4. Then act. What they asked to add, move or tick off, do now, after a search for an existing match, and check the receipt. A gap you only noticed becomes one offer. After an unclear result look in Sol before trying again. Invite or share only when they named the person.
5. Goals change only on the owner's word: read goals, propose one short upsert with the current revision (long-term aims and why, near milestones, current priority, decisions, dated corrections), and keep what they did not mention. Tasks and events stay in Sol. No secrets, no guesses.`
