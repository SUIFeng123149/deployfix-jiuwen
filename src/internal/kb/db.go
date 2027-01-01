package kb

// KBStore 是 `kb/db.py::KBStore` 的只读对位。
type KBStore struct {
	deps   Deps
	dbPath string
	conn   SQLiteConn
}

func NewKBStore(deps Deps, dbPath string) (*KBStore, error) {
	conn, err := deps.SQLite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	return &KBStore{deps: deps, dbPath: dbPath, conn: conn}, nil
}

func (s *KBStore) Close() {
	if s != nil && s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
}

func (s *KBStore) GetCaseBySignature(sigHash string) (*FixCase, error) {
	cursor, err := s.conn.Execute(CaseBySignatureSQL, sigHash)
	if err != nil {
		return nil, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return nil, err
	}
	if !hasRow {
		return nil, nil
	}
	return RowToCase(row)
}

func (s *KBStore) GetCase(caseID string) (*FixCase, error) {
	cursor, err := s.conn.Execute(CaseByIDSQL, caseID)
	if err != nil {
		return nil, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return nil, err
	}
	if !hasRow {
		return nil, nil
	}
	return RowToCase(row)
}

func (s *KBStore) ListCases(limit int, status *string) ([]*FixCase, error) {
	var (
		cursor SQLiteCursor
		err    error
	)
	if status != nil {
		cursor, err = s.conn.Execute(ListCasesByStatusSQL, *status, limit)
	} else {
		cursor, err = s.conn.Execute(ListCasesSQL, limit)
	}
	if err != nil {
		return nil, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return nil, err
	}
	out := make([]*FixCase, 0, len(rows))
	for _, row := range rows {
		item, err := RowToCase(row)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *KBStore) SignatureHits(sigHash string) (int, error) {
	cursor, err := s.conn.Execute(SignatureHitsSQL, sigHash)
	if err != nil {
		return 0, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return 0, err
	}
	if !hasRow || len(row) == 0 {
		return 0, nil
	}
	return asInt(row[0])
}
