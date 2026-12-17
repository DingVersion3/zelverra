package services

import "context"

// Personal data: the fact bank, imported resumes and cover letters, the
// cloud opt-in and the copy panel. None of it is ever written to a log, and
// none of it goes to an AI model except a resume import the user started,
// read by a local model or by a cloud model the user opted in to.

// EventImportReading fires when the AI reading of imported files changes
// state.
const EventImportReading = "import:reading"

// ImportReadingEvent carries the reading's new state.
type ImportReadingEvent struct {
	State ReadingState `json:"state"`
	Error string       `json:"error"`
}

// FactBank is the user's own details, as they confirmed them. It feeds the
// copy panel and is never sent to an AI model.
type FactBank struct {
	Contact    Contact      `json:"contact"`
	Experience []Experience `json:"experience"`
	Projects   []Project    `json:"projects"`
	Skills     []Skill      `json:"skills"`
	Education  []Education  `json:"education"`
}

// Contact is how employers reach the user. Every field may be empty.
type Contact struct {
	FullName string        `json:"fullName"`
	Email    string        `json:"email"`
	Phone    string        `json:"phone"`
	Location string        `json:"location"`
	Links    []ContactLink `json:"links"`
}

// ContactLink is a labelled link, such as a portfolio or GitHub profile.
type ContactLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Experience is one job. ID 0 means not saved yet. Start and End are as the
// user writes them ("Mar 2021", "Present").
type Experience struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Company  string `json:"company"`
	Location string `json:"location"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Summary  string `json:"summary"`
}

// Project is one project. ID 0 means not saved yet.
type Project struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Summary string   `json:"summary"`
	Stack   []string `json:"stack"`
}

// Skill is one skill. ID 0 means not saved yet.
type Skill struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Education is one school, course or certificate. ID 0 means not saved yet.
type Education struct {
	ID     int64  `json:"id"`
	School string `json:"school"`
	Degree string `json:"degree"`
	Field  string `json:"field"`
	Start  string `json:"start"`
	End    string `json:"end"`
}

// FileKind is what an imported file is.
type FileKind string

const (
	FileResume      FileKind = "resume"
	FileCoverLetter FileKind = "cover_letter"
)

// FileFormat is how an imported file was read.
type FileFormat string

const (
	FormatPDF  FileFormat = "pdf"
	FormatDOCX FileFormat = "docx"
	FormatText FileFormat = "text"
)

// ImportedFile is one imported resume or cover letter. Its contents never
// leave the backend except as plain text for the copy panel.
type ImportedFile struct {
	ID         int64      `json:"id"`
	Kind       FileKind   `json:"kind"`
	Name       string     `json:"name"`
	Format     FileFormat `json:"format"`
	Size       int64      `json:"size"`
	ImportedAt string     `json:"importedAt"`
	// TextFound is false when no text could be pulled out, such as a
	// scanned PDF: the user is told to import a text version.
	TextFound bool `json:"textFound"`
}

// ReadingState is where the AI reading of the imported files stands.
type ReadingState string

const (
	// ReadingIdle: nothing has been read yet, or the draft was confirmed
	// or discarded.
	ReadingIdle ReadingState = "idle"
	// ReadingRunning: a model is reading the files.
	ReadingRunning ReadingState = "reading"
	// ReadingDone: Draft holds the fields read, for the user to review.
	ReadingDone ReadingState = "done"
	// ReadingFailed: Error says why; ReadFiles tries again.
	ReadingFailed ReadingState = "failed"
	// ReadingNeedsConsent: no local model can read them, but a cloud
	// model could after the opt-in (ConsentService).
	ReadingNeedsConsent ReadingState = "needs_consent"
	// ReadingNoModel: no model can read them; the copy panel uses the
	// plain text instead.
	ReadingNoModel ReadingState = "no_model"
)

// ImportStatus is the import screen's state.
type ImportStatus struct {
	Files   []ImportedFile `json:"files"`
	Reading ReadingState   `json:"reading"`
	Error   string         `json:"error"`
	// Draft is the fields a model read from the files, for the user to
	// correct and confirm. Nil unless Reading is done.
	Draft *FactBank `json:"draft"`
	// Model is the model that read the draft.
	Model string `json:"model"`
}

// CloudConsent is whether personal data may go to cloud models.
type CloudConsent struct {
	Given   bool   `json:"given"`
	GivenAt string `json:"givenAt"`
	// Models are the cloud models that have passed the check set. Covered
	// ones are those the consent was given for; a model added later is not
	// covered until the user opts in again.
	Models []ConsentModel `json:"models"`
}

// ConsentModel is one cloud model personal data could go to.
type ConsentModel struct {
	SlotID int64  `json:"slotId"`
	Name   string `json:"name"`
	// Key names this model's opt-in. Pass the keys of the models shown to
	// GiveCloudConsent; it changes when the model or its server changes.
	Key     string `json:"key"`
	Covered bool   `json:"covered"`
}

// CopySource is where the copy panel's text comes from.
type CopySource string

const (
	CopyFromFactBank  CopySource = "fact_bank"
	CopyFromPlainText CopySource = "plain_text"
	CopyEmpty         CopySource = "empty"
)

// CopyPanel is the user's details ready to copy into an application form.
type CopyPanel struct {
	Source CopySource  `json:"source"`
	Groups []CopyGroup `json:"groups"`
	// PlainText is the resume's text, when there is no fact bank.
	PlainText string `json:"plainText"`
}

// CopyGroup is a heading and its fields, such as "Contact" or one job.
type CopyGroup struct {
	Title  string      `json:"title"`
	Fields []CopyField `json:"fields"`
}

// CopyField is one labelled value with a copy button.
type CopyField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// personalData is what the personal-data services stand on: the
// encrypted store in personal_store.go.
type personalData interface {
	factBank(ctx context.Context) (FactBank, error)
	saveContact(ctx context.Context, c Contact) (Contact, error)
	saveExperience(ctx context.Context, e Experience) (Experience, error)
	saveProject(ctx context.Context, p Project) (Project, error)
	saveSkill(ctx context.Context, s Skill) (Skill, error)
	saveEducation(ctx context.Context, e Education) (Education, error)
	deleteEntry(ctx context.Context, section string, id int64) error

	importStatus(ctx context.Context) (ImportStatus, error)
	chooseFiles(ctx context.Context, kind FileKind) ([]ImportedFile, error)
	removeFile(ctx context.Context, id int64) error
	readFiles(ctx context.Context) (ImportStatus, error)
	confirmDraft(ctx context.Context, fb FactBank) (FactBank, error)
	discardDraft(ctx context.Context) error

	cloudConsent(ctx context.Context) (CloudConsent, error)
	giveConsent(ctx context.Context, keys []string) (CloudConsent, error)
	withdrawConsent(ctx context.Context) error
	erase(ctx context.Context) error
	locked() bool

	copyPanel(ctx context.Context) (CopyPanel, error)
}

// FactBankService reads and edits the fact bank.
type FactBankService struct{ d personalData }

// GetFactBank returns the whole fact bank. Empty sections are empty lists.
func (s *FactBankService) GetFactBank(ctx context.Context) (FactBank, error) {
	return s.d.factBank(ctx)
}

// SaveContact replaces the contact details and returns them as saved.
func (s *FactBankService) SaveContact(ctx context.Context, c Contact) (Contact, error) {
	return s.d.saveContact(ctx, c)
}

// SaveExperience adds a job (ID 0) or updates one, and returns it saved.
func (s *FactBankService) SaveExperience(ctx context.Context, e Experience) (Experience, error) {
	return s.d.saveExperience(ctx, e)
}

// DeleteExperience removes a job.
func (s *FactBankService) DeleteExperience(ctx context.Context, id int64) error {
	return s.d.deleteEntry(ctx, "experience", id)
}

// SaveProject adds a project (ID 0) or updates one, and returns it saved.
func (s *FactBankService) SaveProject(ctx context.Context, p Project) (Project, error) {
	return s.d.saveProject(ctx, p)
}

// DeleteProject removes a project.
func (s *FactBankService) DeleteProject(ctx context.Context, id int64) error {
	return s.d.deleteEntry(ctx, "project", id)
}

// SaveSkill adds a skill (ID 0) or updates one, and returns it saved.
func (s *FactBankService) SaveSkill(ctx context.Context, sk Skill) (Skill, error) {
	return s.d.saveSkill(ctx, sk)
}

// DeleteSkill removes a skill.
func (s *FactBankService) DeleteSkill(ctx context.Context, id int64) error {
	return s.d.deleteEntry(ctx, "skill", id)
}

// SaveEducation adds a school or certificate (ID 0) or updates one, and
// returns it saved.
func (s *FactBankService) SaveEducation(ctx context.Context, e Education) (Education, error) {
	return s.d.saveEducation(ctx, e)
}

// DeleteEducation removes a school or certificate.
func (s *FactBankService) DeleteEducation(ctx context.Context, id int64) error {
	return s.d.deleteEntry(ctx, "education", id)
}

// IsLocked reports whether the saved personal data can't be unlocked:
// its key is missing from the system's credential store or is a different
// one. Every read or write then fails until the key is back (unlock the
// keyring and restart) or the data is erased.
func (s *FactBankService) IsLocked(ctx context.Context) (bool, error) {
	return s.d.locked(), nil
}

// ErasePersonalData deletes the fact bank, the imported files, any draft
// and the cloud opt-in, and starts again with a new key. It works while
// the data is locked. It cannot be undone.
func (s *FactBankService) ErasePersonalData(ctx context.Context) error {
	return s.d.erase(ctx)
}

// ImportService imports resumes and cover letters and has them read.
type ImportService struct{ d personalData }

// GetImport returns the imported files and where their reading stands.
func (s *ImportService) GetImport(ctx context.Context) (ImportStatus, error) {
	return s.d.importStatus(ctx)
}

// ChooseFiles opens the system's file picker for PDF, .docx, .txt and .md
// files and imports the ones chosen as the given kind. It returns the
// files imported: none when the user cancels.
func (s *ImportService) ChooseFiles(ctx context.Context, kind FileKind) ([]ImportedFile, error) {
	return s.d.chooseFiles(ctx, kind)
}

// RemoveFile deletes an imported file and its text.
func (s *ImportService) RemoveFile(ctx context.Context, id int64) error {
	return s.d.removeFile(ctx, id)
}

// ReadFiles has a model read the imported files into fact bank fields, in
// the background: a local model, or a cloud model the user opted in to. It
// returns the status at once (reading, needs_consent or no_model) and fires
// import:reading when the reading ends.
func (s *ImportService) ReadFiles(ctx context.Context) (ImportStatus, error) {
	return s.d.readFiles(ctx)
}

// ConfirmDraft saves the corrected draft as the fact bank, replacing what
// was there, and clears the draft.
func (s *ImportService) ConfirmDraft(ctx context.Context, fb FactBank) (FactBank, error) {
	return s.d.confirmDraft(ctx, fb)
}

// DiscardDraft throws the draft away; the fact bank is unchanged.
func (s *ImportService) DiscardDraft(ctx context.Context) error {
	return s.d.discardDraft(ctx)
}

// ConsentService records whether personal data may go to cloud models.
type ConsentService struct{ d personalData }

// GetCloudConsent returns the consent and the cloud models it would cover.
func (s *ConsentService) GetCloudConsent(ctx context.Context) (CloudConsent, error) {
	return s.d.cloudConsent(ctx)
}

// GiveCloudConsent opts in to sending personal data to the cloud models
// the user was shown, named by their keys from GetCloudConsent. If the
// cloud models changed since, it records nothing and returns an error:
// fetch the list again and show it. Models added later need a new opt-in.
func (s *ConsentService) GiveCloudConsent(ctx context.Context, keys []string) (CloudConsent, error) {
	return s.d.giveConsent(ctx, keys)
}

// WithdrawCloudConsent opts out: personal data goes to local models only.
func (s *ConsentService) WithdrawCloudConsent(ctx context.Context) error {
	return s.d.withdrawConsent(ctx)
}

// CopyPanelService gives the user's details ready to copy.
type CopyPanelService struct{ d personalData }

// GetCopyPanel returns the fact bank as labelled fields, or the resume's
// plain text when the fact bank is empty.
func (s *CopyPanelService) GetCopyPanel(ctx context.Context) (CopyPanel, error) {
	return s.d.copyPanel(ctx)
}
