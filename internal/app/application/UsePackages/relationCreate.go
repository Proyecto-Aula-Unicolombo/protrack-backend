package usepackages

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	related "protrack-backend/internal/app/application/UsePackages/related"
	"protrack-backend/internal/app/domain/entities"
	"protrack-backend/internal/app/domain/ports/repository"
)

var ErrMissingRelatedInput = errors.New("missing related input")

func CreateOrFetchRelatedEntitiesFromDTOs(
	ctx context.Context,
	tx *sql.Tx,
	addressRepo repository.AddressPackageRepository,
	comercialRepo repository.ComercialInformationRepository,
	senderRepo repository.SenderRepository,
	receiverRepo repository.ReceiverRepository,
	input CreatePackageInput,
) (
	*entities.AddressPackage,
	*entities.ComercialInformation,
	*entities.Sender,
	*entities.Receiver,
	error,
) {
	if input.AddressPackage == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: addresspackage", ErrMissingRelatedInput)
	}

	// Always create a dedicated address row so delivery_instructions and geocoded coordinates are never overwritten
	addrEntity := mapAddressInputToEntity(input.AddressPackage)
	if err := addressRepo.Create(ctx, tx, addrEntity); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create addresspackage: %w", err)
	}

	if input.ComercialInformation == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: comercialinformation", ErrMissingRelatedInput)
	}
	cominfoEntity := mapComercialInputToEntity(input.ComercialInformation)
	if err := comercialRepo.Create(ctx, tx, cominfoEntity); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create comercialinformation: %w", err)
	}

	var senderEntity *entities.Sender
	var err error
	if input.SenderID > 0 {
		senderEntity, err = senderRepo.GetByID(ctx, input.SenderID)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("find sender by id: %w", err)
		}
	} else {
		senderEntity, err = senderRepo.FindByEmailOrDocument(ctx, "", input.SenderDocument)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, nil, fmt.Errorf("find sender: %w", err)
		}
	}
	if senderEntity == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: sender", ErrRelatedEntityNotFound)
	}

	if input.Receiver == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: receiver", ErrMissingRelatedInput)
	}
	// Upsert atomically inside tx scoped by tenant_id (uq_receivers_tenant_email)
	receiverEntity := mapReceiverInputToEntity(input.Receiver)
	receiverEntity.TenantID = input.TenantID
	if err := receiverRepo.Create(ctx, tx, receiverEntity); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create receiver: %w", err)
	}

	return addrEntity, cominfoEntity, senderEntity, receiverEntity, nil
}

func mapAddressInputToEntity(in *related.AdressPackageInput) *entities.AddressPackage {
	if in == nil {
		return nil
	}
	return &entities.AddressPackage{
		Origin:               in.Origin,
		Destination:          in.Destination,
		DeliveryInstructions: in.DeliveryInstructions,
	}
}

func mapComercialInputToEntity(in *related.ComercialInformationInput) *entities.ComercialInformation {
	if in == nil {
		return nil
	}
	return &entities.ComercialInformation{
		CostSending: in.CostSending,
		IsPaid:      in.IsPaid,
	}
}

func mapSenderInputToEntity(in *related.SenderInput) *entities.Sender {
	if in == nil {
		return nil
	}
	return &entities.Sender{
		Name:        in.Name,
		Document:    in.Document,
		Address:     in.Address,
		PhoneNumber: in.PhoneNumber,
		Email:       in.Email,
	}
}

func mapReceiverInputToEntity(in *related.ReceiverInput) *entities.Receiver {
	if in == nil {
		return nil
	}
	return &entities.Receiver{
		Name:        in.Name,
		LastName:    in.LastName,
		PhoneNumber: in.PhoneNumber,
		Email:       in.Email,
	}
}
