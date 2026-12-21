package usepackages

import (
	"context"
	"fmt"
	related "protrack-backend/internal/app/application/UsePackages/related"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/ports/repository"
	services "protrack-backend/internal/app/domain/services/package"
	"protrack-backend/internal/app/domain/tenantctx"
)

type CreatePackageInput struct {
	NumPackage           string
	DescriptionContent   *string
	Weight               *float64
	Dimension            *string
	DeclaredValue        *float64
	TypePackage          *string
	IsFragile            bool
	AddressPackage       *related.AdressPackageInput
	StatusDelivery       *related.StatusDeliveryInput
	ComercialInformation *related.ComercialInformationInput
	Receiver             *related.ReceiverInput
	SenderID             uint
	SenderDocument       string
	TenantID             uint
}

type CreatePackageOutput struct {
	ID         uint
	NumPackage string
}

type CreatePackageUseCase struct {
	txProvider    repository.TxProvider
	packageRepo   repository.PackageRepository
	addressRepo   repository.AddressPackageRepository
	comercialRepo repository.ComercialInformationRepository
	senderRepo    repository.SenderRepository
	receiverRepo  repository.ReceiverRepository
	domainSvc     *services.ValidatePackageService
}

func NewCreatePackageUseCase(
	txProvider repository.TxProvider,
	packageRepo repository.PackageRepository,
	addressRepo repository.AddressPackageRepository,
	comercialRepo repository.ComercialInformationRepository,
	senderRepo repository.SenderRepository,
	receiverRepo repository.ReceiverRepository,
	domainSvc *services.ValidatePackageService,
) *CreatePackageUseCase {
	return &CreatePackageUseCase{
		txProvider:    txProvider,
		packageRepo:   packageRepo,
		addressRepo:   addressRepo,
		comercialRepo: comercialRepo,
		senderRepo:    senderRepo,
		receiverRepo:  receiverRepo,
		domainSvc:     domainSvc,
	}
}

func (uc *CreatePackageUseCase) Execute(ctx context.Context, input CreatePackageInput) (*CreatePackageOutput, error) {

	if err := ValidateCreateInput(input); err != nil {
		return nil, err
	}
	if err := ValidateBusinessRules(uc.domainSvc, input); err != nil {
		return nil, err
	}

	//  Iniciar transacción
	tx, err := uc.txProvider.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = uc.txProvider.RollbackTx(ctx, tx)
		}
	}()

	// Crear o verificar relacionadas dentro de la tx (fail-closed tenant_id)
	tenantID := input.TenantID
	if tenantID == 0 {
		if scope, ok := tenantctx.FromContext(ctx); ok {
			tid, err := scope.WriteTenantID()
			if err != nil {
				return nil, err
			}
			tenantID = tid
		}
	}
	if tenantID == 0 {
		return nil, tenantctx.ErrMissingTenantContext
	}
	addr, cominfo, sender, receiver, err := CreateOrFetchRelatedEntitiesFromDTOs(
		ctx,
		tx,
		uc.addressRepo,
		uc.comercialRepo,
		uc.senderRepo,
		uc.receiverRepo,
		input,
	)
	if err != nil {
		return nil, err
	}
	//  Preparar entidad Package y persistir
	pkg := &entities.Package{
		TenantID:               tenantID,
		NumPackage:             input.NumPackage,
		Status:                 "pendiente",
		DescriptionContent:     input.DescriptionContent,
		Weight:                 input.Weight,
		Dimension:              input.Dimension,
		DeclaredValue:          input.DeclaredValue,
		TypePackage:            input.TypePackage,
		IsFragile:              input.IsFragile,
		AddressPackageID:       addr.ID,
		ComercialInformationID: cominfo.ID,
		SenderID:               sender.ID,
		ReceiverID:             receiver.ID,
	}

	if err := uc.packageRepo.Create(ctx, tx, pkg); err != nil {
		return nil, fmt.Errorf("create package: %w", err)
	}

	//  Commit
	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	committed = true

	return &CreatePackageOutput{
		ID:         pkg.ID,
		NumPackage: pkg.NumPackage,
	}, nil
}

// ExecuteBulk crea múltiples paquetes en una sola transacción
func (uc *CreatePackageUseCase) ExecuteBulk(ctx context.Context, inputs []CreatePackageInput) ([]*CreatePackageOutput, error) {
	if len(inputs) == 0 {
		return nil, fmt.Errorf("no packages provided")
	}

	// Validar todos los inputs primero
	for i, input := range inputs {
		if err := ValidateCreateInput(input); err != nil {
			return nil, fmt.Errorf("package %d validation error: %w", i+1, err)
		}
		if err := ValidateBusinessRules(uc.domainSvc, input); err != nil {
			return nil, fmt.Errorf("package %d business rules error: %w", i+1, err)
		}
	}

	// Iniciar transacción única para todos los paquetes
	tx, err := uc.txProvider.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = uc.txProvider.RollbackTx(ctx, tx)
		}
	}()

	outputs := make([]*CreatePackageOutput, 0, len(inputs))

	// Crear cada paquete dentro de la misma transacción
	for i, input := range inputs {
		// Crear o verificar entidades relacionadas
		addr, cominfo, sender, receiver, err := CreateOrFetchRelatedEntitiesFromDTOs(
			ctx,
			tx,
			uc.addressRepo,
			uc.comercialRepo,
			uc.senderRepo,
			uc.receiverRepo,
			input,
		)
		if err != nil {
			return nil, fmt.Errorf("package %d related entities error: %w", i+1, err)
		}

		// Preparar entidad Package
		tID := input.TenantID
		if tID == 0 {
			if scope, ok := tenantctx.FromContext(ctx); ok {
				tID, _ = scope.WriteTenantID()
			}
		}
		if tID == 0 {
			return nil, tenantctx.ErrMissingTenantContext
		}
		pkg := &entities.Package{
			TenantID:               tID,
			NumPackage:             input.NumPackage,
			Status:                 "pendiente",
			DescriptionContent:     input.DescriptionContent,
			Weight:                 input.Weight,
			Dimension:              input.Dimension,
			DeclaredValue:          input.DeclaredValue,
			TypePackage:            input.TypePackage,
			IsFragile:              input.IsFragile,
			AddressPackageID:       addr.ID,
			ComercialInformationID: cominfo.ID,
			SenderID:               sender.ID,
			ReceiverID:             receiver.ID,
		}

		// Persistir paquete
		if err := uc.packageRepo.Create(ctx, tx, pkg); err != nil {
			return nil, fmt.Errorf("package %d create error: %w", i+1, err)
		}

		outputs = append(outputs, &CreatePackageOutput{
			ID:         pkg.ID,
			NumPackage: pkg.NumPackage,
		})
	}

	// Commit de la transacción
	if err := uc.txProvider.CommitTx(ctx, tx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	committed = true

	return outputs, nil
}
