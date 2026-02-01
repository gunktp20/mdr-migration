package main

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"

	_ "github.com/microsoft/go-mssqldb"
)

// ============================================================
// Standalone Transactions Migration Script
// For spare_transaction records WITHOUT reportID
// ============================================================
// Field Mapping:
//   spare_transaction.Date        -> transaction_groups.date
//   spare_transaction.Type_ID     -> transaction_groups.type (1=receive, 2=withdraw)
//   spare_transaction.DAN         -> transaction_groups.dan_mmr
//   spare_transaction.WO          -> transaction_groups.wo_tag
//   spare_transaction.PO          -> transaction_groups.po_tag
//   spare_transaction.Updateby    -> transaction_groups.owner_name
//   spare_transaction.Detail      -> transaction_groups.detail
//   spare_transaction.reportID    -> transaction_groups.report_id (NULL for standalone)
//   spare_data.MESC               -> transaction_items.material_no
//   spare_transaction.Qty         -> transaction_items.quantity
//   spare_transaction.Location    -> transaction_items.location
//   spare_transaction.Shelf       -> transaction_items.shelf
//   spare_transaction.Container   -> transaction_items.container
//   spare_transaction.siteID      -> transaction_items.plant (via master_site.site_abbr)
//                                    G2S/G2N=1602, ZPQ=4101, ZOC/ZMS=8401, ART=1201
// ============================================================

type SpareTransaction struct {
	ID          int
	SparepartID int
	Date        sql.NullTime
	DAN         string
	WO          string
	PO          string
	Updateby    string
	Detail      string
	TypeID      int
	Qty         int
	Location    string
	Container   string
	Shelf       string
	SiteID      sql.NullInt64
	Status      sql.NullInt64
	ReportID    sql.NullInt64
	CreatedBy   sql.NullString
	ModifiedBy  sql.NullString
	Created     sql.NullTime
	Modified    sql.NullTime
}

type SpareTransactionType struct {
	ID     int
	Name   string
	SiteID sql.NullInt64
	Status sql.NullInt64
}

type SpareData struct {
	ID   int
	MESC sql.NullString
}

type MasterSite struct {
	ID       int
	SiteName sql.NullString
	SiteAbbr sql.NullString
}

func main() {
	// Get backup name from command line argument
	// Usage: go run migrate_standalone_transactions.go PTTEPi_MDR_20260115
	backupName := "MDR_115"
	if len(os.Args) > 1 {
		backupName = os.Args[1]
	} else {
		fmt.Println("Usage: go run migrate_standalone_transactions.go <backup_name>")
		fmt.Println("Example: go run migrate_standalone_transactions.go PTTEPi_MDR_20260115")
		fmt.Println("Using default: PTTEPi_MDR")
	}
	fmt.Printf("Backup name: %s\n", backupName)

	// Windows Authentication - no need to specify user/password
	connString := "server=localhost;database=MDR_115;integrated security=true;encrypt=disable"

	db, err := sql.Open("sqlserver", connString)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error connecting to database: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		fmt.Fprintf(os.Stderr, "Error pinging database: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Connected to database successfully!")

	// Load lookup data
	transactionTypes, err := loadTransactionTypes(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading transaction types: %v\n", err)
		os.Exit(1)
	}

	spareDataMap, err := loadSpareDataMap(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading spare data: %v\n", err)
		os.Exit(1)
	}

	masterSites, err := loadMasterSites(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading master sites: %v\n", err)
		os.Exit(1)
	}

	// Load standalone transactions (no reportID)
	transactions, err := loadStandaloneTransactions(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading standalone transactions: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Loaded %d standalone transactions (without reportID)\n", len(transactions))

	// Generate SQL file
	outputFile := fmt.Sprintf("migration_standalone_transactions_%s.sql", backupName)
	file, err := os.Create(outputFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error creating output file: %v\n", err)
		os.Exit(1)
	}
	defer file.Close()

	file.WriteString("-- Migration SQL for standalone transactions (no reportID)\n")
	file.WriteString(fmt.Sprintf("-- Source Database: %s (SQL Server spare_transaction)\n", backupName))
	file.WriteString("-- Target Database: PostgreSQL (transaction_groups, transaction_items)\n")
	file.WriteString("-- Generated at: " + time.Now().Format("2006-01-02 15:04:05") + "\n\n")
	file.WriteString("BEGIN;\n\n")

	count := 0
	for _, txn := range transactions {
		// Map transaction type: 1=Receive, 2=Withdraw
		txnType := "withdraw" // default
		if t, ok := transactionTypes[txn.TypeID]; ok {
			if strings.ToLower(t.Name) == "receive" {
				txnType = "receive"
			}
		}

		// Get material_no from spare_data
		materialNo := "UNKNOWN"
		if sd, ok := spareDataMap[txn.SparepartID]; ok && sd.MESC.Valid && sd.MESC.String != "" {
			materialNo = sd.MESC.String
		}

		// Prepare date
		txnDate := "CURRENT_TIMESTAMP"
		if txn.Date.Valid {
			txnDate = fmt.Sprintf("'%s'", txn.Date.Time.Format("2006-01-02"))
		}

		// Prepare owner_name
		ownerName := txn.Updateby
		if ownerName == "" && txn.CreatedBy.Valid {
			ownerName = txn.CreatedBy.String
		}

		// Prepare timestamps
		txnCreatedAt := "CURRENT_TIMESTAMP"
		if txn.Created.Valid {
			txnCreatedAt = fmt.Sprintf("'%s'", txn.Created.Time.Format("2006-01-02 15:04:05"))
		}

		txnUpdatedAt := "CURRENT_TIMESTAMP"
		if txn.Modified.Valid {
			txnUpdatedAt = fmt.Sprintf("'%s'", txn.Modified.Time.Format("2006-01-02 15:04:05"))
		}

		// Write DO block
		file.WriteString(fmt.Sprintf("-- Standalone Transaction ID %d\n", txn.ID))
		file.WriteString("DO $$\nDECLARE\n  new_group_id BIGINT;\nBEGIN\n")

		// INSERT transaction_groups (report_id is NULL)
		file.WriteString(fmt.Sprintf("  INSERT INTO transaction_groups (date, type, dan_mmr, wo_tag, po_tag, owner_name, detail, created_at, updated_at, report_id) VALUES (%s, '%s', %s, %s, %s, %s, %s, %s, %s, NULL) RETURNING id INTO new_group_id;\n",
			txnDate,
			txnType,
			escapeSQLString(txn.DAN),
			escapeSQLString(txn.WO),
			escapeSQLString(txn.PO),
			escapeSQLString(ownerName),
			escapeSQLString(txn.Detail),
			txnCreatedAt,
			txnUpdatedAt,
		))

		// INSERT transaction_items
		// Get plant from siteID -> master_site.site_abbr -> plant code
		plant := "NULL"
		if txn.SiteID.Valid {
			if site, ok := masterSites[int(txn.SiteID.Int64)]; ok {
				siteAbbr := ""
				if site.SiteAbbr.Valid {
					siteAbbr = site.SiteAbbr.String
				}
				plantCode := siteAbbrToPlant(siteAbbr)
				if plantCode != "" {
					plant = fmt.Sprintf("'%s'", plantCode)
				}
			}
		}
		file.WriteString(fmt.Sprintf("  INSERT INTO transaction_items (group_id, material_no, quantity, plant, location, shelf, container, created_at, updated_at) VALUES (new_group_id, %s, %d, %s, %s, %s, %s, %s, %s);\n",
			escapeSQLString(materialNo),
			txn.Qty,
			plant,
			escapeSQLString(txn.Location),
			escapeSQLString(txn.Shelf),
			escapeSQLString(txn.Container),
			txnCreatedAt,
			txnUpdatedAt,
		))

		file.WriteString("END $$;\n\n")
		count++
	}

	file.WriteString("\nCOMMIT;\n")

	fmt.Printf("\nMigration SQL generated successfully!\n")
	fmt.Printf("Output file: %s\n", outputFile)
	fmt.Printf("Total standalone transactions: %d\n", count)
}

func loadStandaloneTransactions(db *sql.DB) ([]SpareTransaction, error) {
	query := `
		SELECT ID, Sparepart_ID, Date, DAN, WO, PO, Updateby, Detail, Type_ID, Qty,
			   Location, Container, Shelf, siteID, status, reportID, CreatedBy, ModifiedBy, Created, Modified
		FROM spare_transaction
		WHERE reportID IS NULL
		ORDER BY ID
	`

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var transactions []SpareTransaction
	for rows.Next() {
		var t SpareTransaction
		err := rows.Scan(
			&t.ID, &t.SparepartID, &t.Date, &t.DAN, &t.WO, &t.PO,
			&t.Updateby, &t.Detail, &t.TypeID, &t.Qty, &t.Location, &t.Container,
			&t.Shelf, &t.SiteID, &t.Status, &t.ReportID, &t.CreatedBy, &t.ModifiedBy,
			&t.Created, &t.Modified,
		)
		if err != nil {
			return nil, err
		}
		transactions = append(transactions, t)
	}

	return transactions, rows.Err()
}

func loadTransactionTypes(db *sql.DB) (map[int]SpareTransactionType, error) {
	query := `SELECT ID, Name, siteID, status FROM spare_transaction_type`

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[int]SpareTransactionType)
	for rows.Next() {
		var t SpareTransactionType
		err := rows.Scan(&t.ID, &t.Name, &t.SiteID, &t.Status)
		if err != nil {
			return nil, err
		}
		result[t.ID] = t
	}

	return result, rows.Err()
}

func loadSpareDataMap(db *sql.DB) (map[int]SpareData, error) {
	query := `SELECT ID, MESC FROM spare_data`

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[int]SpareData)
	for rows.Next() {
		var s SpareData
		err := rows.Scan(&s.ID, &s.MESC)
		if err != nil {
			return nil, err
		}
		result[s.ID] = s
	}

	return result, rows.Err()
}

func escapeSQLString(s string) string {
	if s == "" {
		return "NULL"
	}
	escaped := strings.ReplaceAll(s, "'", "''")
	escaped = strings.ReplaceAll(escaped, "\\", "\\\\")
	escaped = strings.ReplaceAll(escaped, "\x00", "")
	return fmt.Sprintf("'%s'", escaped)
}

func loadMasterSites(db *sql.DB) (map[int]MasterSite, error) {
	query := `SELECT id, site_name, site_abbr FROM master_site`

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[int]MasterSite)
	for rows.Next() {
		var ms MasterSite
		err := rows.Scan(&ms.ID, &ms.SiteName, &ms.SiteAbbr)
		if err != nil {
			return nil, err
		}
		result[ms.ID] = ms
	}

	return result, rows.Err()
}

// siteAbbrToPlant converts site_abbr to plant code
// G2S/G2N = 1602, ZPQ = 4101, ZOC/ZMS = 8401, ART = 1201
func siteAbbrToPlant(siteAbbr string) string {
	switch siteAbbr {
	case "G2S", "G2N":
		return "1602"
	case "ZPQ":
		return "4101"
	case "ZOC", "ZMS":
		return "8401"
	case "ART":
		return "1201"
	default:
		return ""
	}
}
