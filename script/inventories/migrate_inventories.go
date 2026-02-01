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
// Inventories Migration Script
// Migrate spare_data -> inventories
// ============================================================
// Field Mapping:
//   spare_data.MESC         -> inventories.material_no (UNIQUE)
//   spare_data.Partno       -> inventories.part_no
//   spare_data.Manufacturer -> inventories.manufacture
//   spare_data.Model        -> inventories.model
//   spare_data.Description  -> inventories.detail
//   spare_data.Minqty       -> inventories.min_qty
//   spare_data.Remark       -> inventories.remark
//   spare_data.Status       -> inventories.is_deleted (Status != 0 means deleted)
//   spare_data.SiteID       -> inventories.asset (via master_site.site_abbr)
//                              G2S=GBS, G2N=GBN, ZPQ=ZTK, ZOC/ZMS=ATL, ART=ART
// ============================================================

type SpareData struct {
	ID           int
	GroupID      int
	SubgroupID   sql.NullInt64
	DisciplineID int
	Package      sql.NullString
	Category     sql.NullString
	MESC         sql.NullString
	Manufacturer sql.NullString
	Model        sql.NullString
	Partno       sql.NullString
	Serialno     sql.NullString
	TagID        sql.NullString
	Description  sql.NullString
	Remark       sql.NullString
	Qty          int
	Minqty       int
	SiteID       sql.NullInt64
	Status       sql.NullInt64
	SyncDate     sql.NullTime
}

type MasterSite struct {
	ID       int
	SiteName sql.NullString
	SiteAbbr sql.NullString
}

func main() {
	// Get backup name from command line argument
	// Usage: go run migrate_inventories.go PTTEPi_MDR_20260115
	// backupName := "PTTEPi_MDR"
	backupName := "MDR_115"
	if len(os.Args) > 1 {
		backupName = os.Args[1]
	} else {
		fmt.Println("Usage: go run migrate_inventories.go <backup_name>")
		fmt.Println("Example: go run migrate_inventories.go PTTEPi_MDR_20260115")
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

	// Load master_sites
	masterSites, err := loadMasterSites(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading master sites: %v\n", err)
		os.Exit(1)
	}

	// Load spare_data
	spareData, err := loadSpareData(db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading spare data: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Loaded %d spare_data records\n", len(spareData))

	// Generate SQL file
	outputFile := fmt.Sprintf("migration_inventories_%s.sql", backupName)
	file, err := os.Create(outputFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error creating output file: %v\n", err)
		os.Exit(1)
	}
	defer file.Close()

	file.WriteString("-- Migration SQL for inventories table\n")
	file.WriteString(fmt.Sprintf("-- Source Database: %s (SQL Server spare_data)\n", backupName))
	file.WriteString("-- Target Database: PostgreSQL (inventories)\n")
	file.WriteString("-- Generated at: " + time.Now().Format("2006-01-02 15:04:05") + "\n\n")
	file.WriteString("-- Note: Uses ON CONFLICT DO UPDATE to handle duplicates on material_no\n\n")
	file.WriteString("BEGIN;\n\n")

	count := 0
	skipped := 0

	for _, sd := range spareData {
		// Skip if no MESC (material_no is required and unique)
		if !sd.MESC.Valid || sd.MESC.String == "" {
			skipped++
			continue
		}

		// Prepare values
		materialNo := escapeSQLString(sd.MESC.String)
		partNo := escapeSQLString(getStringOrEmpty(sd.Partno))
		manufacture := escapeSQLString(getStringOrEmpty(sd.Manufacturer))
		model := escapeSQLString(getStringOrEmpty(sd.Model))
		detail := escapeSQLString(getStringOrEmpty(sd.Description))
		remark := escapeSQLString(getStringOrEmpty(sd.Remark))

		minQty := sd.Minqty

		// Status: 0 or NULL = active, other = deleted
		isDeleted := "false"
		if sd.Status.Valid && sd.Status.Int64 != 0 {
			isDeleted = "true"
		}

		// Get asset from siteID -> master_site.site_abbr -> asset code
		asset := "''"
		if sd.SiteID.Valid {
			if site, ok := masterSites[int(sd.SiteID.Int64)]; ok {
				siteAbbr := ""
				if site.SiteAbbr.Valid {
					siteAbbr = site.SiteAbbr.String
				}
				assetCode := siteAbbrToAsset(siteAbbr)
				if assetCode != "" {
					asset = fmt.Sprintf("'%s'", assetCode)
				}
			}
		}

		// Timestamps
		createdAt := "CURRENT_TIMESTAMP"
		if sd.SyncDate.Valid {
			createdAt = fmt.Sprintf("'%s'", sd.SyncDate.Time.Format("2006-01-02 15:04:05"))
		}

		// INSERT with ON CONFLICT DO UPDATE (upsert)
		file.WriteString(fmt.Sprintf("-- Spare Data ID %d (MESC: %s)\n", sd.ID, sd.MESC.String))
		file.WriteString(fmt.Sprintf("INSERT INTO inventories (material_no, part_no, manufacture, model, detail, min_qty, remark, asset, is_deleted, created_date, updated_date, created_at, updated_at) VALUES (%s, %s, %s, %s, %s, %d, %s, %s, %s, %s, CURRENT_TIMESTAMP, %s, CURRENT_TIMESTAMP)\n",
			materialNo,
			partNo,
			manufacture,
			model,
			detail,
			minQty,
			remark,
			asset,
			isDeleted,
			createdAt,
			createdAt,
		))
		file.WriteString(fmt.Sprintf("ON CONFLICT (material_no) DO UPDATE SET part_no = %s, manufacture = %s, model = %s, detail = %s, min_qty = %d, remark = %s, asset = %s, is_deleted = %s, updated_date = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP;\n\n",
			partNo,
			manufacture,
			model,
			detail,
			minQty,
			remark,
			asset,
			isDeleted,
		))

		count++
	}

	file.WriteString("\nCOMMIT;\n")

	fmt.Printf("\nMigration SQL generated successfully!\n")
	fmt.Printf("Output file: %s\n", outputFile)
	fmt.Printf("Total inventories: %d\n", count)
	fmt.Printf("Skipped (no MESC): %d\n", skipped)
}

func loadSpareData(db *sql.DB) ([]SpareData, error) {
	query := `
		SELECT ID, Group_ID, Subgroup_ID, Discipline_ID, Package, Category, MESC,
			   Manufacturer, Model, Partno, Serialno, Tag_ID, Description, Remark,
			   Qty, Minqty, SiteID, Status, syncDate
		FROM spare_data
		ORDER BY ID
	`

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []SpareData
	for rows.Next() {
		var s SpareData
		err := rows.Scan(
			&s.ID, &s.GroupID, &s.SubgroupID, &s.DisciplineID, &s.Package, &s.Category,
			&s.MESC, &s.Manufacturer, &s.Model, &s.Partno, &s.Serialno, &s.TagID,
			&s.Description, &s.Remark, &s.Qty, &s.Minqty, &s.SiteID, &s.Status, &s.SyncDate,
		)
		if err != nil {
			return nil, err
		}
		result = append(result, s)
	}

	return result, rows.Err()
}

func getStringOrEmpty(ns sql.NullString) string {
	if ns.Valid {
		return ns.String
	}
	return ""
}

func escapeSQLString(s string) string {
	if s == "" {
		return "''"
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

// siteAbbrToAsset converts site_abbr to asset code
// G2S=GBS, G2N=GBN, ZPQ=ZTK, ZOC/ZMS=ATL, ART=ART
func siteAbbrToAsset(siteAbbr string) string {
	switch siteAbbr {
	case "G2S":
		return "GBS"
	case "G2N":
		return "GBN"
	case "ZPQ":
		return "ZTK"
	case "ZOC", "ZMS":
		return "ATL"
	case "ART":
		return "ART"
	default:
		return ""
	}
}
